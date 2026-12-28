package agent

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"path/filepath"
	"testing"
	"time"
)

func TestIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seed")
	if _, err := clientKeys(path, false); err == nil {
		t.Fatal("missing seed accepted")
	}
	keys, err := clientKeys(path, true)
	if err != nil || !validKey(keys.PublicKey) || validKey(keys.SecretKey) {
		t.Fatal("invalid keypair", err)
	}
	again, err := clientKeys(path, true)
	if err != nil || again != keys {
		t.Fatal("identity changed", err)
	}
}
func TestCandidates(t *testing.T) {
	for _, tc := range []struct {
		address    string
		wan, local bool
	}{
		{"127.0.0.1:45", false, true}, {"10.0.0.1:1", false, false}, {"192.168.1.1:45", false, false},
		{"100.64.0.1:123", false, false}, {"169.254.1.1:1", false, false}, {"0.0.0.0:0", false, false},
		{"[::1]:12", false, false}, {"1.1.1.1:123", true, false}, {"bad", false, false},
	} {
		for _, local := range []bool{true, false} {
			_, err := parseCandidates([]string{tc.address}, local)
			if (err == nil) != (local && tc.local || !local && tc.wan) {
				t.Errorf("unexpected candidate decision %s local=%t", tc.address, local)
			}
		}
	}
}
func TestPinAndFixedTarget(t *testing.T) {
	cert, pin, err := ephemeralCertificate()
	if err != nil || verifyPin(pin)(cert.Certificate, nil) != nil || verifyPin("wrong")(cert.Certificate, nil) == nil {
		t.Fatal("pin check failed", err)
	}
	out := fixedOutbound{target: "127.0.0.1:1"}
	if _, err := out.TCP(nil, "other:80"); err == nil || err.Error() != "destination \"other:80\" rejected" {
		t.Fatal(err)
	}
	if _, err := out.UDP(nil, syntheticTarget); err == nil {
		t.Fatal("UDP allowed")
	}
}
func TestWaitAnswer(t *testing.T) {
	s := &sidecar{sidecarProcess: &sidecarProcess{}, events: make(chan sidecarEvent, 3)}
	for _, id := range []string{"other", "desired"} {
		data, _ := json.Marshal(messageEvent{id, controlMessage{V: 1, Type: "punch_answer", RequestID: "abc", Auth: id}})
		s.events <- sidecarEvent{"message", data}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	answer, err := waitAnswer(ctx, s, "desired", "abc")
	if err != nil || answer.Auth != "desired" {
		t.Fatal("incorrect session", err)
	}
}

type testTunnel struct{}

func (testTunnel) TCP(string) (net.Conn, error) {
	a, b := net.Pipe()
	go func() {
		defer b.Close()
		buf := make([]byte, 32768)
		for {
			n, err := b.Read(buf)
			if err != nil {
				return
			}
			if _, err = b.Write(buf[:n]); err != nil {
				return
			}
		}
	}()
	return a, nil
}
func TestTransfer(t *testing.T) {
	if err := echo(testTunnel{}, 1048576); err != nil {
		t.Fatal(err)
	}
	if err := forward(context.Background(), testTunnel{}, "0.0.0.0:9000"); err == nil {
		t.Fatal("non-loopback listener")
	}
}

func TestEgress(t *testing.T) {
	a, _ := parseCandidates([]string{"1.1.1.1:10"}, false)
	b, _ := parseCandidates([]string{"1.1.1.1:20"}, false)
	c, _ := parseCandidates([]string{"8.8.8.8:20"}, false)
	if !sameEgress(a, b) || sameEgress(a, c) {
		t.Fatal("incorrect public IPv4 comparison")
	}
}

func TestMappingPattern(t *testing.T) {
	a := netip.MustParseAddrPort("1.1.1.1:1000")
	b := netip.MustParseAddrPort("1.1.1.1:2000")
	c := netip.MustParseAddrPort("8.8.8.8:1000")
	for samples, want := range map[[3]netip.AddrPort]string{
		{a, a, a}: "same mapping across both destinations",
		{a, b, a}: "different public ports across destinations",
		{a, c, a}: "different public addresses across destinations",
		{a, b, c}: "unstable mapping to first destination",
	} {
		if got := mappingPattern(samples); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestBridgePeer(t *testing.T) {
	socket := func() *net.UDPConn {
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	trusted, other := socket(), socket()
	conn := &bridgeConn{socket(), trusted.LocalAddr().(*net.UDPAddr).AddrPort()}
	conn.SetDeadline(time.Now().Add(time.Second))
	if _, err := conn.WriteTo([]byte("data"), other.LocalAddr()); err == nil {
		t.Fatal("accepted a different destination")
	}
	for _, src := range []*net.UDPConn{other, trusted} {
		if _, err := src.WriteTo([]byte(src.LocalAddr().String()), conn.LocalAddr()); err != nil {
			t.Fatal(err)
		}
	}
	buf := make([]byte, 128)
	n, _, err := conn.ReadFrom(buf)
	if err != nil || string(buf[:n]) != trusted.LocalAddr().String() {
		t.Fatal("wrong bridge peer", err)
	}
}
