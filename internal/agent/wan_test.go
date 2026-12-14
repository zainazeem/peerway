package agent

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	hyerrors "github.com/apernet/hysteria/core/v2/errors"
)

// Simulate propagation and link serialization in each direction. The actual
// Hysteria, Salamander, framed TCP and loopback echo stack runs unchanged.
type scheduledPacket struct {
	payload []byte
	to      net.Addr
	due     time.Time
}
type testLink struct {
	net.PacketConn
	queue chan scheduledPacket
	done  chan struct{}
	once  sync.Once
	mu    sync.Mutex
	next  time.Time
}

func (c *testLink) WriteTo(b []byte, addr net.Addr) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	due := time.Now().Add(30 * time.Millisecond)
	if c.next.After(due) {
		due = c.next
	}
	c.next = due.Add(time.Duration(len(b)) * time.Second / 1000000)
	select {
	case c.queue <- scheduledPacket{bytes.Clone(b), addr, c.next}:
		return len(b), nil
	case <-c.done:
		return 0, net.ErrClosed
	default:
		return len(b), nil // drop on overflow
	}
}
func (c *testLink) Close() error {
	c.once.Do(func() { close(c.done) })
	return c.PacketConn.Close()
}
func newTestLink(t *testing.T) *testLink {
	c := &testLink{PacketConn: testSocket(t), queue: make(chan scheduledPacket, 128), done: make(chan struct{})}
	t.Cleanup(func() { c.Close() })
	go func() {
		for {
			select {
			case <-c.done:
				return
			case p := <-c.queue:
				if delay := time.Until(p.due); delay > 0 {
					time.Sleep(delay)
				}
				_, _ = c.PacketConn.WriteTo(p.payload, p.to)
			}
		}
	}()
	return c
}

func TestWANProfile(t *testing.T) {
	if os.Getenv("PEERWAY_PROFILE") != "1" {
		t.Skip("opt-in delayed link benchmark")
	}
	t.Run("baseline", func(t *testing.T) { profileLink(t, false) })
	t.Run("pipelined", func(t *testing.T) { profileLink(t, true) })
}
func profileLink(t *testing.T, fast bool) {
	origin, stop, err := startEcho()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	cert, pin, err := ephemeralCertificate()
	if err != nil {
		t.Fatal(err)
	}
	auth, _ := randomSecret(32)
	secret, _ := randomSecret(32)
	host, client := newTestLink(t), newTestLink(t)
	server, err := serveHysteria(host, cert, auth, secret, fixedOutbound{framed: true, target: origin})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go server.Serve()
	cl, err := openHysteria(client, host.LocalAddr().(*net.UDPAddr).AddrPort(), controlMessage{CertPin: pin, Auth: auth, Salamander: secret}, fast)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	tunnel := framedTunnel{cl}
	trial := func(size int) time.Duration {
		data := make([]byte, size)
		rand.Read(data)
		got := make([]byte, size)
		start := time.Now()
		stream, err := tunnel.TCP(syntheticTarget)
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		stream.SetDeadline(time.Now().Add(10 * time.Second))
		done := make(chan error, 1)
		go func() {
			_, err := stream.Write(data)
			if err == nil {
				err = stream.(*frameConn).CloseWrite()
			}
			done <- err
		}()
		if _, err = io.ReadFull(stream, got); err != nil {
			t.Fatal(err)
		}
		if err = <-done; err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(data, got) {
			t.Fatal("corrupt echo")
		}
		return time.Since(start)
	}
	var short, bulk []time.Duration
	for range 7 {
		short = append(short, trial(512))
	}
	for range 3 {
		bulk = append(bulk, trial(1048576))
	}
	slices.Sort(short)
	slices.Sort(bulk)
	t.Logf("median stream echo %v, median verified 1 MiB %.2f Mbps", short[3].Round(time.Millisecond), 8.388608/bulk[1].Seconds())
}

// A refusal is now delivered on the first read. It must stay scoped to that
// stream, including when the caller has already sent the first application bytes.
func TestFastOpenRefusal(t *testing.T) {
	host, client := testSocket(t), testSocket(t)
	cert, pin, err := ephemeralCertificate()
	if err != nil {
		t.Fatal(err)
	}
	auth, _ := randomSecret(32)
	secret, _ := randomSecret(32)
	server, err := serveHysteria(host, cert, auth, secret, fixedOutbound{target: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go server.Serve()
	cl, err := connectHysteria(client, host.LocalAddr().(*net.UDPAddr).AddrPort(), controlMessage{CertPin: pin, Auth: auth, Salamander: secret})
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	stream, err := cl.TCP("unavailable.invalid:80")
	if err != nil {
		t.Fatal(err)
	}
	stream.SetDeadline(time.Now().Add(3 * time.Second))
	_, _ = stream.Write([]byte("first bytes"))
	var buf [1]byte
	_, err = stream.Read(buf[:])
	stream.Close()
	var refused hyerrors.DialError
	if !errors.As(err, &refused) {
		t.Fatalf("expected target refusal, got %v", err)
	}
	health, err := cl.TCP(healthTarget)
	if err != nil {
		t.Fatal(err)
	}
	defer health.Close()
	health.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err = io.ReadFull(health, buf[:]); err != nil || buf[0] != 1 {
		t.Fatal("refusal disrupted session", err)
	}
}
