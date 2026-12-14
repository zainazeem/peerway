package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"

	"github.com/apernet/hysteria/extras/v2/realm"
)

// A shared path has a loopback hop to Bare. Only the sidecar owns the WAN
// socket. A separate path sends directly from Go after the second punch.
type dataPath struct {
	net.PacketConn
	observed     []netip.AddrPort
	bridge       netip.AddrPort
	local        bool
	daemonShared bool
}

type bridgeConn struct {
	*net.UDPConn
	peer netip.AddrPort
}

func (c *bridgeConn) ReadFrom(buf []byte) (int, net.Addr, error) {
	for {
		n, from, err := c.ReadFromUDPAddrPort(buf)
		if err != nil {
			return 0, nil, err
		}
		if from == c.peer {
			return n, net.UDPAddrFromAddrPort(from), nil
		}
	}
}
func (c *bridgeConn) WriteTo(buf []byte, addr net.Addr) (int, error) {
	a, ok := addr.(*net.UDPAddr)
	if !ok || a.AddrPort().Addr().Unmap() != c.peer.Addr() || a.Port != int(c.peer.Port()) {
		return 0, errors.New("invalid bridge destination")
	}
	return c.WriteToUDPAddrPort(buf, c.peer)
}

func openPath(ctx context.Context, s *sidecar, id, tag, mode string, stun []string) (*dataPath, error) {
	local := stun == nil
	if mode == "" {
		conn, candidates, err := newDataSocket(ctx, stun)
		if err != nil {
			return nil, err
		}
		fmt.Println("Independent socket, candidate count:", len(candidates))
		return &dataPath{PacketConn: conn, observed: candidates, local: local}, nil
	}
	if mode != "shared" {
		return nil, errors.New("unknown data path")
	}
	loopback := netip.MustParseAddr("127.0.0.1")
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: loopback.AsSlice()})
	if err != nil {
		return nil, err
	}
	var reply struct {
		Port uint16
		Peer string
	}
	params := map[string]any{"connectionId": id, "port": conn.LocalAddr().(*net.UDPAddr).Port, "tag": tag}
	if err = s.call(ctx, "bridge.open", params, &reply); err != nil {
		conn.Close()
		return nil, fmt.Errorf("open shared UDP path: %w", err)
	}
	ap, err := netip.ParseAddrPort(reply.Peer)
	if err != nil || !validReport(ap, local, s.monitor != nil) || reply.Port == 0 {
		conn.Close()
		return nil, errors.New("unexpected shared peer address")
	}
	bridge := netip.AddrPortFrom(loopback, reply.Port)
	fmt.Println("Shared UDP socket     ✓ direct peer endpoint")
	return &dataPath{PacketConn: &bridgeConn{conn, bridge}, observed: []netip.AddrPort{ap}, bridge: bridge, local: local, daemonShared: s.monitor != nil}, nil
}

func (p *dataPath) connect(ctx context.Context, peer []netip.AddrPort, meta realm.PunchMetadata) (netip.AddrPort, error) {
	if !p.local && !p.daemonShared && sameEgress(p.observed, peer) {
		return netip.AddrPort{}, errors.New("same public IPv4 address, check hotspot")
	}
	if p.bridge.IsValid() {
		// Both sides reported the address seen on their actual control socket.
		// The remote report is diagnostic only, never a forwarding destination.
		return p.bridge, nil
	}
	result, err := realm.Punch(ctx, p.PacketConn, p.observed, peer, meta, realm.PunchConfig{Timeout: 8 * time.Second})
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("direct data connection could not be established: UDP hole punch failed: %w", err)
	}
	if !permitted(result.PeerAddr, p.local) {
		return netip.AddrPort{}, errors.New("unexpected data path")
	}
	fmt.Println("Independent UDP punch ✓")
	return result.PeerAddr, nil
}

// Compare A-B-A from a single socket. This is a diagnostic, not an assumption
// about mappings to the actual peer. No external address is written to logs.
func checkMappings(ctx context.Context, servers []string) error {
	if len(servers) < 2 || servers[0] == servers[1] {
		return errors.New("two distinct STUN servers required")
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		return err
	}
	defer conn.Close()
	var samples [3]netip.AddrPort
	for i, server := range []string{servers[0], servers[1], servers[0]} {
		addrs, err := realm.Discover(ctx, conn, realm.STUNConfig{Servers: []string{server}, Timeout: 5 * time.Second})
		if err != nil {
			return fmt.Errorf("STUN sample %d: %w", i+1, err)
		}
		if len(addrs) != 1 {
			return fmt.Errorf("STUN sample %d inconclusive, got %d mappings", i+1, len(addrs))
		}
		samples[i] = addrs[0]
	}
	fmt.Println("STUN A-B-A:", mappingPattern(samples))
	return nil
}

func mappingPattern(samples [3]netip.AddrPort) string {
	a, b, c := samples[0], samples[1], samples[2]
	switch {
	case a != c:
		return "unstable mapping to first destination"
	case a.Addr() != b.Addr():
		return "different public addresses across destinations"
	case a.Port() != b.Port():
		return "different public ports across destinations"
	default:
		return "same mapping across both destinations"
	}
}
