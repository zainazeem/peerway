package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net"
	"net/netip"
	"time"
)

// The authenticated control socket determines the only permitted peer IP.
// Never use a remote candidate list to choose where to send LAN packets.
func (p *dataPath) lanPeer() netip.Addr {
	if p.daemonShared && !p.local && p.bridge.IsValid() && len(p.observed) == 1 {
		ip := p.observed[0].Addr()
		if ip.Is4() && ip.IsPrivate() {
			return ip
		}
	}
	return netip.Addr{}
}

// Bind only on the local interface used to reach the private peer.
func lanSocket(ip netip.Addr) (*net.UDPConn, error) {
	if !ip.Is4() || !ip.IsPrivate() {
		return nil, errors.New("not a private peer")
	}
	route, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: ip.AsSlice(), Port: 9})
	if err != nil {
		return nil, err
	}
	src := route.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
	route.Close()
	if !src.IsPrivate() {
		return nil, errors.New("not a local interface")
	}
	return net.ListenUDP("udp4", &net.UDPAddr{IP: src.AsSlice()})
}

// Three independent 128-bit, single-session tokens are exchanged in Noise.
// A bounded round trip proves the new socket works in both directions before
// committing. Only the final Noise answer selects this path. QUIC still
// authenticates the pinned certificate and per-session credentials as usual.
func acceptProbe(c *net.UDPConn, ip netip.Addr, tokens []byte) netip.AddrPort {
	var buf [32]byte
	var peer netip.AddrPort
	for {
		n, from, err := c.ReadFromUDPAddrPort(buf[:])
		if err != nil {
			return netip.AddrPort{}
		}
		if from.Addr() != ip || from.Port() < 1024 || n != 16 {
			continue
		}
		if bytes.Equal(buf[:n], tokens[:16]) {
			peer = from
			_, _ = c.WriteToUDPAddrPort(tokens[16:32], peer)
		} else if from == peer && bytes.Equal(buf[:n], tokens[32:]) {
			return peer
		}
	}
}

func tryProbe(c *net.UDPConn, addr netip.AddrPort, tokens []byte) bool {
	var buf [32]byte
	for range 3 {
		if _, err := c.WriteToUDPAddrPort(tokens[:16], addr); err != nil {
			return false
		}
		c.SetReadDeadline(time.Now().Add(90 * time.Millisecond))
		for {
			n, from, err := c.ReadFromUDPAddrPort(buf[:])
			if err != nil {
				break
			}
			if from != addr || !bytes.Equal(buf[:n], tokens[16:32]) {
				continue
			}
			_, err = c.WriteToUDPAddrPort(tokens[32:], addr)
			return err == nil
		}
	}
	return false
}

func (p *dataPath) useLAN(c *bridgeConn) {
	c.SetReadDeadline(time.Time{})
	p.PacketConn.Close()
	p.PacketConn = c
	p.bridge = c.peer
}

func (p *dataPath) offerLAN(ctx context.Context, s *sidecar, id, req string) bool {
	ip := p.lanPeer()
	if !ip.IsValid() {
		return false
	}
	socket, err := lanSocket(ip)
	if err != nil {
		return false
	}
	challenge, err := randomSecret(48)
	if err != nil {
		socket.Close()
		return false
	}
	msg := controlMessage{V: 1, Type: "lan_probe", RequestID: req, LANPort: socket.LocalAddr().(*net.UDPAddr).AddrPort().Port(), Probe: challenge}
	if err := sendControl(ctx, s, id, msg); err != nil {
		socket.Close()
		return false
	}
	tokens, _ := base64.RawURLEncoding.DecodeString(challenge)
	socket.SetReadDeadline(time.Now().Add(450 * time.Millisecond))
	addr := acceptProbe(socket, ip, tokens)
	if !addr.IsValid() {
		socket.Close()
		return false
	}
	p.useLAN(&bridgeConn{socket, addr})
	return true
}

func (p *dataPath) probeLAN(msg controlMessage) *bridgeConn {
	ip := p.lanPeer()
	tokens, err := base64.RawURLEncoding.Strict().DecodeString(msg.Probe)
	if err != nil || len(tokens) != 48 || !ip.IsValid() || msg.LANPort < 1024 {
		return nil
	}
	socket, err := lanSocket(ip)
	if err != nil {
		return nil
	}
	addr := netip.AddrPortFrom(ip, msg.LANPort)
	if !tryProbe(socket, addr, tokens) {
		socket.Close()
		return nil
	}
	return &bridgeConn{socket, addr}
}
