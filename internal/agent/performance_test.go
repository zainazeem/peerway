package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestStableRouteChange(t *testing.T) {
	a := netip.MustParseAddr("192.168.1.2")
	b := netip.MustParseAddr("172.20.10.3")
	var tracker sourceTracker
	for _, ip := range []netip.Addr{a, a, b, a, b, {}, b} {
		if tracker.changed(ip) {
			t.Fatal("unstable source caused reconnect")
		}
	}
	if !tracker.changed(b) || tracker.changed(b) {
		t.Fatal("expected one change")
	}
	d := new(daemon)
	d.setNode(nil)
	old := d.networkContext()
	d.mu.Lock()
	d.rotateNetwork()
	d.mu.Unlock()
	if old.Err() == nil || d.networkContext().Err() != nil {
		t.Fatal("generation did not advance")
	}
	if err := d.dialSlot(old); !errors.Is(err, context.Canceled) {
		t.Fatal("stale dial")
	}
}

func TestAdaptiveRetry(t *testing.T) {
	if retryDelay(0, 22*time.Second) >= time.Second {
		t.Fatal("healthy path delay")
	}
	if retryDelay(1, 0) >= time.Second || retryDelay(2, 0) <= retryDelay(1, 0) {
		t.Fatal("first retries")
	}
	if retryDelay(7, 11*time.Second) != 11*time.Second || retryDelay(1, 18*time.Second) < 18*time.Second || retryDelay(40, 0) != 30*time.Second {
		t.Fatal("cooldown or cap")
	}
}
func testSocket(t *testing.T) *net.UDPConn {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}
func TestProbeBothDirections(t *testing.T) {
	host, client := testSocket(t), testSocket(t)
	addr := host.LocalAddr().(*net.UDPAddr).AddrPort()
	tokens := bytes.Repeat([]byte{1}, 48)
	tokens[16] = 2
	tokens[32] = 3
	host.SetReadDeadline(time.Now().Add(time.Second))
	got := make(chan netip.AddrPort, 1)
	go func() { got <- acceptProbe(host, addr.Addr(), tokens) }()
	if !tryProbe(client, addr, tokens) {
		t.Fatal("probe failed")
	}
	if peer := <-got; peer != client.LocalAddr().(*net.UDPAddr).AddrPort() {
		t.Fatal("wrong probe peer")
	}
}
func TestRejectUnverifiedProbe(t *testing.T) {
	c, other := testSocket(t), testSocket(t)
	addr := c.LocalAddr().(*net.UDPAddr).AddrPort()
	tokens := bytes.Repeat([]byte{1}, 48)
	other.WriteToUDPAddrPort(make([]byte, 16), addr)
	c.SetReadDeadline(time.Now().Add(40 * time.Millisecond))
	if acceptProbe(c, addr.Addr(), tokens).IsValid() {
		t.Fatal("invalid proof accepted")
	}
	for _, ip := range []string{"8.8.8.8:2000", "127.0.0.1:2000", "169.254.1.1:2000"} {
		p := dataPath{bridge: addr, daemonShared: true, observed: []netip.AddrPort{netip.MustParseAddrPort(ip)}}
		if p.lanPeer().IsValid() {
			t.Fatal("off-LAN negotiation")
		}
	}
}
func TestSharedFallback(t *testing.T) {
	for _, native := range []bool{false, true} {
		s := &sidecar{sidecarProcess: &sidecarProcess{}, events: make(chan sidecarEvent, 2)}
		p := &dataPath{PacketConn: testSocket(t), daemonShared: true, bridge: netip.MustParseAddrPort("127.0.0.1:5000"), observed: []netip.AddrPort{netip.MustParseAddrPort("192.168.1.1:4000")}}
		original := p.PacketConn
		for _, kind := range []string{"lan_probe", "punch_answer"} {
			raw, _ := json.Marshal(messageEvent{"id", controlMessage{V: 1, Type: kind, RequestID: "a", LAN: native, LANPort: 1}})
			s.events <- sidecarEvent{"message", raw}
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_, err := waitPathAnswer(ctx, s, "id", "a", p)
		cancel()
		if (err != nil) != native || original != p.PacketConn {
			t.Fatal("incorrect fallback", native, err)
		}
	}
}
