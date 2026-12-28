package agent

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/netip"
	"strings"
	"time"

	hyclient "github.com/apernet/hysteria/core/v2/client"
	hyserver "github.com/apernet/hysteria/core/v2/server"
	"github.com/apernet/hysteria/extras/v2/obfs"
	"github.com/apernet/hysteria/extras/v2/realm"
)

const syntheticTarget = "peerway.internal:443"

type controlMessage struct {
	LAN        bool                `json:"lan,omitempty"`
	LANPort    uint16              `json:"lanPort,omitempty"`
	Probe      string              `json:"probe,omitempty"`
	TCPFrame   string              `json:"tcpFrame,omitempty"`
	Path       string              `json:"path,omitempty"`
	V          int                 `json:"v"`
	Type       string              `json:"type"`
	RequestID  string              `json:"requestId"`
	Candidates []string            `json:"candidates,omitempty"`
	Punch      realm.PunchMetadata `json:"punch,omitempty"`
	Auth       string              `json:"auth,omitempty"`
	Salamander string              `json:"salamander,omitempty"`
	CertPin    string              `json:"certPin,omitempty"`
}

type staticAuth string

func (a staticAuth) Authenticate(_ net.Addr, auth string, _ uint64) (bool, string) {
	return auth == string(a), "spike"
}

type fixedOutbound struct {
	framed bool
	target string
	http   *pipeListener
}

func (o fixedOutbound) TCP(_ *hyserver.RequestInfo, requested string) (net.Conn, error) {
	if requested == healthTarget {
		a, b := net.Pipe()
		go func() { defer b.Close(); b.SetDeadline(time.Now().Add(5 * time.Second)); b.Write([]byte{1}) }()
		return a, nil
	}
	if requested != syntheticTarget {
		return nil, fmt.Errorf("destination %q rejected", requested)
	}
	if o.http != nil {
		return o.http.dial()
	}
	conn, err := net.DialTimeout("tcp", o.target, 5*time.Second)
	if err != nil {
		return nil, errors.New("configured TCP service unavailable")
	}
	if o.framed {
		return framedTarget(conn.(*net.TCPConn)), nil
	}
	return conn, nil
}

func (fixedOutbound) UDP(*hyserver.RequestInfo, string) (hyserver.UDPConn, error) {
	return nil, errors.New("UDP forwarding disabled")
}

func (fixedOutbound) CheckUDP(*hyserver.RequestInfo, string) error {
	return errors.New("UDP forwarding disabled")
}

type oneConnFactory struct{ conn net.PacketConn }

func (f oneConnFactory) New(net.Addr) (net.PacketConn, error) { return f.conn, nil }

func newDataSocket(ctx context.Context, stunServers []string) (*net.UDPConn, []netip.AddrPort, error) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		return nil, nil, err
	}
	port := uint16(conn.LocalAddr().(*net.UDPAddr).Port)
	if stunServers == nil {
		return conn, []netip.AddrPort{netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), port)}, nil
	}
	public, err := realm.Discover(ctx, conn, realm.STUNConfig{Servers: stunServers, Timeout: 5 * time.Second})
	if err != nil {
		conn.Close()
		return nil, nil, fmt.Errorf("STUN discovery failed: %w", err)
	}
	var candidates []netip.AddrPort
	for _, addr := range public {
		if permitted(addr, false) {
			candidates = append(candidates, addr)
		}
	}
	if len(candidates) == 0 {
		conn.Close()
		return nil, nil, errors.New("STUN returned no public IPv4 mapping")
	}
	return conn, candidates, nil
}

var sharedRange = netip.MustParsePrefix("100.64.0.0/10")

func permitted(ap netip.AddrPort, local bool) bool {
	a := ap.Addr()
	if !a.Is4() || ap.Port() == 0 {
		return false
	}
	if local {
		return a.IsLoopback()
	}
	return a.IsGlobalUnicast() && !a.IsPrivate() && !sharedRange.Contains(a)
}

func candidateStrings(values []netip.AddrPort) []string {
	result := make([]string, len(values))
	for i, value := range values {
		result[i] = value.String()
	}
	return result
}

func parseCandidates(values []string, local bool) ([]netip.AddrPort, error) {
	return parseReports(values, local, false)
}

// Only accept LAN addresses as descriptions of an established shared socket.
// Never use private reports as independent punch destinations.
func validReport(ap netip.AddrPort, local, lan bool) bool {
	return permitted(ap, local) || (lan && !local && ap.Addr().Is4() && ap.Addr().IsPrivate() && ap.Port() != 0)
}
func parseReports(values []string, local, lan bool) ([]netip.AddrPort, error) {
	if len(values) > 16 {
		return nil, errors.New("too many candidates")
	}
	result := make([]netip.AddrPort, len(values))
	for i, value := range values {
		candidate, err := netip.ParseAddrPort(value)
		if err != nil || !validReport(candidate, local, lan) {
			return nil, fmt.Errorf("invalid punch candidate %q", value)
		}
		result[i] = candidate
	}
	if len(result) == 0 {
		return nil, errors.New("peer supplied no punch candidates")
	}
	return result, nil
}

func randomSecret(bytes int) (string, error) {
	value := make([]byte, bytes)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}

func ephemeralCertificate() (tls.Certificate, string, error) {
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	now := time.Now()
	template := x509.Certificate{
		SerialNumber: big.NewInt(now.UnixNano()),
		NotBefore:    now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:    []string{"peerway.invalid"},
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &privateKey.PublicKey, privateKey)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	pin := sha256.Sum256(der)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: privateKey}, hex.EncodeToString(pin[:]), nil
}

func verifyPin(want string) func([][]byte, [][]*x509.Certificate) error {
	return func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
		if len(rawCerts) != 1 {
			return errors.New("expected one peer certificate")
		}
		got := sha256.Sum256(rawCerts[0])
		if !strings.EqualFold(hex.EncodeToString(got[:]), want) {
			return errors.New("TLS certificate pin mismatch")
		}
		return nil
	}
}

func serveHysteria(conn net.PacketConn, cert tls.Certificate, auth, salamander string, outbound fixedOutbound) (hyserver.Server, error) {
	secret, err := base64.RawURLEncoding.DecodeString(salamander)
	if err != nil {
		return nil, err
	}
	wrapped, err := obfs.WrapPacketConnSalamander(conn, secret)
	if err != nil {
		return nil, err
	}
	server, err := hyserver.NewServer(&hyserver.Config{
		TLSConfig: hyserver.TLSConfig{Certificates: []tls.Certificate{cert}},
		Conn:      wrapped, Outbound: outbound, DisableUDP: true,
		Authenticator: staticAuth(auth),
	})
	if err != nil {
		return nil, err
	}

	return server, nil
}

func connectHysteria(conn net.PacketConn, serverAddr netip.AddrPort, answer controlMessage) (hyclient.Client, error) {
	return openHysteria(conn, serverAddr, answer, true)
}

func openHysteria(conn net.PacketConn, serverAddr netip.AddrPort, answer controlMessage, fastOpen bool) (hyclient.Client, error) {
	secret, err := base64.RawURLEncoding.DecodeString(answer.Salamander)
	if err != nil {
		return nil, err
	}
	wrapped, err := obfs.WrapPacketConnSalamander(conn, secret)
	if err != nil {
		return nil, err
	}
	client, _, err := hyclient.NewClient(&hyclient.Config{
		// Only pipeline the stream request inside an already authenticated
		// QUIC connection. The first read checks the host's response.
		FastOpen:    fastOpen,
		ConnFactory: oneConnFactory{conn: wrapped},
		ServerAddr:  net.UDPAddrFromAddrPort(serverAddr),
		Auth:        answer.Auth,
		TLSConfig: hyclient.TLSConfig{
			ServerName: "peerway.invalid", InsecureSkipVerify: true,
			VerifyPeerCertificate: verifyPin(answer.CertPin),
		},
	})
	return client, err
}

func startEcho() (string, func(), error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); _, _ = io.Copy(conn, conn) }()
		}
	}()
	return listener.Addr().String(), func() { _ = listener.Close() }, nil
}

func sameEgress(ours, theirs []netip.AddrPort) bool {
	for _, a := range ours {
		for _, b := range theirs {
			if a.Addr() == b.Addr() {
				return true
			}
		}
	}
	return false
}
