package agent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"path/filepath"
	"testing"
	"time"
)

func TestFrameStream(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	a.SetDeadline(time.Now().Add(3 * time.Second))
	b.SetDeadline(time.Now().Add(3 * time.Second))
	first, second := &frameConn{Conn: a}, &frameConn{Conn: b}
	payload := bytes.Repeat([]byte{0, 1, 2, 0, 255}, 50000)
	done := make(chan error, 1)
	go func() {
		if _, err := first.Write(payload); err != nil {
			done <- err
			return
		}
		done <- first.CloseWrite()
	}()
	got, err := io.ReadAll(second)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatal("split frame roundtrip", len(got), err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := first.Write([]byte{1}); !errors.Is(err, net.ErrClosed) {
		t.Fatal("data after FIN", err)
	}
	if err := first.CloseWrite(); err != nil {
		t.Fatal(err)
	}
}

func TestMalformedTCPFrames(t *testing.T) {
	for _, raw := range [][]byte{nil, {0}, {255, 255}, {0, 4, 1, 2}, {0, 1, 1}} {
		a, b := net.Pipe()
		go func() { defer a.Close(); a.Write(raw) }()
		_, err := io.ReadAll(&frameConn{Conn: b})
		b.Close()
		if err == nil {
			t.Fatal("accepted truncated or oversized frame")
		}
	}
}

func TestRelayCancellation(t *testing.T) {
	a, b := net.Pipe()
	c, d := net.Pipe()
	defer b.Close()
	defer d.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { relayTCP(ctx, &frameConn{Conn: a}, &frameConn{Conn: c}); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("blocked pumps after cancellation")
	}
}

func TestTCPAddress(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "tcp"))
	for _, addr := range []string{"", "0.0.0.0:0", "localhost:80", "127.0.0.1:00080", "[::]:22"} {
		if _, err := tcpAddress(db, "db", addr); err == nil {
			t.Fatal("accepted", addr)
		}
	}
	addr, err := tcpAddress(db, "db", "127.0.0.1:0")
	if err != nil || !validAddress("client", addr) {
		t.Fatal("automatic endpoint", err)
	}
	r := route{ID: "db", Role: "client", Address: addr}
	if _, err = pair(db, r); err != nil {
		t.Fatal(err)
	}
	if retry, err := tcpAddress(db, "db", "127.0.0.1:0"); err != nil || retry != addr {
		t.Fatal("port changed on retry")
	}
	if _, err := tcpEndpoint(db, "db"); err == nil {
		t.Fatal("pending route has endpoint")
	}
	if _, err := tcpAddress(db, "other", addr); err == nil {
		t.Fatal("port double allocation")
	}
}

func TestTargetEnforcement(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	out := fixedOutbound{framed: true, target: l.Addr().String()}
	for _, request := range []string{"", "other.invalid:80", out.target} {
		if c, err := out.TCP(nil, request); err == nil {
			c.Close()
			t.Fatal("accepted caller's destination")
		}
	}
	if err := out.CheckUDP(nil, syntheticTarget); err == nil {
		t.Fatal("UDP forwarding enabled")
	}
}
