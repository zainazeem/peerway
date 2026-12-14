package agent

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/apernet/hysteria/extras/v2/realm"
)

const defaultSidecar = "sidecar/hyperdht-sidecar.mjs"
const defaultSTUN = "stun.cloudflare.com:3478,stun.l.google.com:19302"

func LegacyMain() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	mode, args := modeAndArgs()
	var err error
	if len(args) > 0 && isAgentCommand(args[0]) {
		err = agentCommand(ctx, mode, args[0], args[1:])
	} else {
		switch mode {
		case "host":
			err = runHost(ctx, args)
		case "client":
			err = runClient(ctx, args)
		default:
			err = errors.New("usage: hybrid-host [flags] | hybrid-client --host-key KEY [flags]")
		}
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "ERROR:", err)
		os.Exit(1)
	}
}

func modeAndArgs() (string, []string) {
	if len(os.Args) > 1 && (os.Args[1] == "host" || os.Args[1] == "client") {
		return os.Args[1], os.Args[2:]
	}
	name := filepath.Base(os.Args[0])
	if strings.HasSuffix(name, "hybrid-host") {
		return "host", os.Args[1:]
	}
	if strings.HasSuffix(name, "hybrid-client") {
		return "client", os.Args[1:]
	}
	return "", nil
}

func commonFlags(name string) (*flag.FlagSet, *string, *string, *string) {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	sidecarPath := flags.String("sidecar", defaultSidecar, "HyperDHT sidecar source")
	bootstrap := flags.String("dht-bootstrap", "", "comma-separated HyperDHT bootstrap nodes")
	stun := flags.String("stun", defaultSTUN, "comma-separated STUN servers")
	return flags, sidecarPath, bootstrap, stun
}

func startDHT(ctx context.Context, sidecarPath, bootstrap string, local bool) (*sidecar, error) {
	return startNode(ctx, sidecarPath, bootstrap, local, false)
}
func startNode(ctx context.Context, sidecarPath, bootstrap string, local, lan bool) (*sidecar, error) {
	s, err := startSidecar(ctx, sidecarPath)
	if err != nil {
		return nil, err
	}
	if local && bootstrap == "" {
		bootstrap = "127.0.0.1:49737"
	}
	params := map[string]any{"local": local, "allowLAN": lan}
	if bootstrap != "" {
		params["bootstrap"] = splitList(bootstrap)
	}
	callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := s.call(callCtx, "node.start", params, nil); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

func runHost(ctx context.Context, args []string) error {
	flags, sidecarPath, bootstrap, stun := commonFlags("hybrid-host")
	allowed := flags.String("allow-client", os.Getenv("PEERWAY_CLIENT_KEY"), "authorized client public key")
	local := flags.Bool("local", false, "loopback-only data path without STUN")
	target := flags.String("target", "", "fixed TCP target; empty starts an echo service")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if !validKey(*allowed) {
		return errors.New("valid --allow-client or PEERWAY_CLIENT_KEY required")
	}
	var err error
	if *target == "" {
		var closeEcho func()
		*target, closeEcho, err = startEcho()
		if err != nil {
			return err
		}
		defer closeEcho()
		fmt.Println("Service               ✓ TCP echo target", *target)
	}
	s, err := startDHT(ctx, *sidecarPath, *bootstrap, *local)
	if err != nil {
		return err
	}
	defer s.close()
	var keys routeKeys
	if err := s.call(ctx, "key.generate", nil, &keys); err != nil {
		return err
	}
	servers := splitList(*stun)
	if *local {
		servers = nil
	}
	return hostRoute(ctx, s, route{ID: "spike", Keys: keys, Peer: *allowed}, *target, servers)
}

func hostRoute(ctx context.Context, s *sidecar, r route, target string, servers []string) error {
	listen := map[string]any{"routeId": r.ID, "keyPair": r.Keys, "allowedRemotePublicKey": r.Peer}
	if err := s.call(ctx, "route.listen", listen, nil); err != nil {
		return err
	}
	if s.monitor == nil {
		fmt.Println("DHT route announced", r.ID)
	}
	s.mark(r.ID, "announced")
	if s.monitor == nil {
		fmt.Println("HOST_PUBLIC_KEY=" + r.Keys.PublicKey)
	}
	var active string
	var stop context.CancelFunc
	var finished chan error
	defer func() {
		if stop != nil {
			stop()
			<-finished
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-s.done:
			return s.exitErr
		case err := <-finished:
			_ = s.call(ctx, "connection.close", map[string]any{"connectionId": active}, nil)
			if err != nil && !errors.Is(err, context.Canceled) {
				fmt.Println("Session failed:", err)
			}
			stop()
			stop = nil
			finished = nil
			active = ""
			s.mark(r.ID, "announced")
			fmt.Println("Ready for next session")
		case event := <-s.events:
			var msg messageEvent
			if json.Unmarshal(event.Params, &msg) != nil || msg.ConnectionID == "" {
				continue
			}
			if (event.Event == "connection.close" || (event.Event == "message" && msg.Message.Type == "finish")) && active == msg.ConnectionID {
				stop()
				continue
			}
			if event.Event != "message" || msg.Message.Type != "punch_offer" || msg.Message.V != 1 {
				continue
			}
			if active == msg.ConnectionID {
				continue
			}
			if active != "" {
				// The firewall admits exactly one client identity. A fresh Noise
				// connection from it supersedes a stale path after a restart.
				stop()
				<-finished
				closeConnection(s, active)
			}
			active = msg.ConnectionID
			session, cancel := context.WithCancel(ctx)
			stop = cancel
			finished = make(chan error, 1)
			s.mark(r.ID, "connected")
			fmt.Println("Control connected to authorized client")
			go func(done chan error) {
				done <- hostSession(session, s, msg.ConnectionID, msg.Message, target, servers)
			}(finished)
		}
	}
}

func hostSession(ctx context.Context, s *sidecar, connectionID string, offer controlMessage, target string, stun []string) error {
	attempt, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	peerCandidates, err := parseReports(offer.Candidates, stun == nil, s.monitor != nil && offer.Path == "shared")
	if err != nil {
		return err
	}
	conn, err := openPath(attempt, s, connectionID, offer.RequestID, offer.Path, stun)
	if err != nil {
		return err
	}
	defer func() { conn.Close() }()
	cert, pin, err := ephemeralCertificate()
	if err != nil {
		return err
	}
	auth, err := randomSecret(32)
	if err != nil {
		return err
	}
	salamander, err := randomSecret(32)
	if err != nil {
		return err
	}
	answer := controlMessage{V: 1, Type: "punch_answer", RequestID: offer.RequestID, Candidates: candidateStrings(conn.observed), Path: offer.Path, Punch: offer.Punch, Auth: auth, Salamander: salamander, CertPin: pin}
	if offer.TCPFrame == tcpFrameVersion && serviceKind(target) == "tcp" {
		answer.TCPFrame = tcpFrameVersion
	}
	if offer.LAN {
		answer.LAN = conn.offerLAN(attempt, s, connectionID, offer.RequestID)
	}
	if err := sendControl(attempt, s, connectionID, answer); err != nil {
		return err
	}
	if _, err := conn.connect(attempt, peerCandidates, offer.Punch); err != nil {
		return err
	}
	outbound := fixedOutbound{target: target, framed: answer.TCPFrame == tcpFrameVersion}
	if strings.Contains(target, "://") {
		listener, closeProxy, err := hostHTTP(target)
		if err != nil {
			return err
		}
		defer closeProxy()
		outbound.http = listener
	}
	server, err := serveHysteria(conn.PacketConn, cert, auth, salamander, outbound)
	if err != nil {
		return err
	}
	defer server.Close()
	fmt.Println("Hysteria listening")
	served := make(chan error, 1)
	go func() { served <- server.Serve() }()
	select {
	case err := <-served:
		return fmt.Errorf("Hysteria stopped: %v", err)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func runClient(ctx context.Context, args []string) error {
	flags, sidecarPath, bootstrap, stun := commonFlags("hybrid-client")
	separate := flags.Bool("separate", false, "use original separate UDP socket and STUN punch")
	identity := flags.String("identity", ".peerway/client.seed", "client identity file")
	initKey := flags.Bool("init", false, "initialize identity and print public key")
	local := flags.Bool("local", false, "loopback-only data path without STUN")
	streams := flags.Int("streams", 1, "number of echo streams on one data connection")
	checkNAT := flags.Bool("check-nat", false, "compare mappings from two STUN servers and exit")
	size := flags.Int64("bytes", 32, "bytes to echo")
	listen := flags.String("listen", "", "forward from 127.0.0.1:PORT instead of testing echo")
	hostKey := flags.String("host-key", "", "host HyperDHT public key")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *checkNAT {
		return checkMappings(ctx, splitList(*stun))
	}
	keys, err := clientKeys(*identity, *initKey)
	if err != nil {
		return err
	}
	if *initKey {
		fmt.Println(keys.PublicKey)
		return nil
	}
	if !validKey(*hostKey) {
		return errors.New("valid --host-key required")
	}
	if *streams < 1 || *size <= 0 {
		return errors.New("--streams and --bytes must be positive")
	}
	servers := splitList(*stun)
	if *local {
		servers = nil
		fmt.Println("Mode: local loopback")
	} else {
		fmt.Println("Mode: WAN (public IPv4 only)")
	}
	started := time.Now()
	s, err := startDHT(ctx, *sidecarPath, *bootstrap, *local)
	if err != nil {
		return err
	}
	defer s.close()
	r := route{ID: "spike", Keys: keys, Peer: *hostKey}
	if *listen != "" {
		r.Role = "client"
	}
	return clientSession(ctx, s, r, servers, *separate, started, func(ctx context.Context, client tunnel) error {
		if *listen != "" {
			return forward(ctx, client, *listen)
		}
		for i := 1; i <= *streams; i++ {
			if err := echo(client, *size); err != nil {
				return fmt.Errorf("stream %d: %w", i, err)
			}
		}
		fmt.Printf("Verified %d stream(s) on one connection\nSPIKE PASS\n", *streams)
		return nil
	})
}

func clientSession(ctx context.Context, s *sidecar, r route, servers []string, separate bool, started time.Time, use func(context.Context, tunnel) error) error {
	dialCtx, cancelDial := context.WithTimeout(ctx, 30*time.Second)
	defer cancelDial()
	connectionID, err := s.dialRoute(dialCtx, r)
	if err != nil {
		return fmt.Errorf("HyperDHT direct control connection failed: %w", err)
	}
	defer closeConnection(s, connectionID)
	fmt.Println("DHT discovery         ✓")
	fmt.Println("Control connected in", time.Since(started).Round(time.Millisecond))
	fmt.Println("Noise channel         ✓")
	attempt, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	requestID, err := randomSecret(12)
	if err != nil {
		return err
	}
	offer := controlMessage{V: 1, Type: "punch_offer", RequestID: requestID, Path: "shared"}
	if r.Role == "client" && !r.HTTP {
		offer.TCPFrame = tcpFrameVersion
	}
	if separate {
		offer.Path = ""
		offer.Punch, err = realm.NewPunchMetadata()
		if err != nil {
			return err
		}
	}
	conn, err := openPath(attempt, s, connectionID, requestID, offer.Path, servers)
	if err != nil {
		return err
	}
	defer func() { conn.Close() }()
	offer.Candidates = candidateStrings(conn.observed)
	offer.LAN = conn.lanPeer().IsValid()
	if err := sendControl(attempt, s, connectionID, offer); err != nil {
		return fmt.Errorf("control candidate offer failed: %w", err)
	}
	defer func() {
		if ctx.Err() != nil {
			return
		} // A stale interface cannot flush a finish frame.
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = sendControl(closeCtx, s, connectionID, controlMessage{V: 1, Type: "finish", RequestID: requestID})
	}()
	answer, err := waitPathAnswer(attempt, s, connectionID, requestID, conn)
	if err != nil {
		return fmt.Errorf("waiting for host candidates failed: %w", err)
	}
	peerCandidates, err := parseReports(answer.Candidates, servers == nil, s.monitor != nil && offer.Path == "shared")
	if err != nil {
		return err
	}
	if answer.TCPFrame != "" && answer.TCPFrame != offer.TCPFrame {
		return errors.New("unexpected TCP framing")
	}
	if offer.Path != answer.Path {
		return errors.New("host did not confirm requested path")
	}
	peer, err := conn.connect(attempt, peerCandidates, offer.Punch)
	if err != nil {
		return err
	}
	stopDial := context.AfterFunc(ctx, func() { conn.Close() })
	defer stopDial()
	client, err := connectHysteria(conn.PacketConn, peer, answer)
	if err != nil {
		return fmt.Errorf("Hysteria QUIC/TLS/auth failed: %w", err)
	}

	fmt.Println("Salamander            ✓")
	fmt.Println("QUIC/TLS pin          ✓")
	fmt.Println("Hysteria auth         ✓")
	fmt.Println("Data connected in", time.Since(started).Round(time.Millisecond))
	if d := s.monitor; d != nil && conn.bridge.IsValid() {
		path := "Public IPv4"
		if conn.local {
			path = "Loopback"
		} else if conn.observed[0].Addr().IsPrivate() {
			path = "Local network"
			if answer.LAN {
				path = "Local network · native UDP"
			}
		}
		d.mu.Lock()
		d.paths[r.ID] = path
		d.mu.Unlock()
		defer func() { d.mu.Lock(); delete(d.paths, r.ID); d.mu.Unlock() }()
	}
	ctx, stopForward := context.WithCancel(ctx)

	done := make(chan error, 1)
	exited := make(chan struct{})
	var transport tunnel = client
	if answer.TCPFrame == tcpFrameVersion {
		fmt.Println("TCP half-close enabled")
		transport = framedTunnel{client}
	}
	go func() { defer close(exited); done <- use(ctx, transport) }()
	defer func() { stopForward(); client.Close(); <-exited }()
	for {
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			return ctx.Err()
		case <-s.done:
			return s.exitErr
		case event := <-s.events:
			if disconnected(event, connectionID) {
				return errors.New("control disconnected")
			}
		}
	}
}

func closeConnection(s *sidecar, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.call(ctx, "connection.close", map[string]any{"connectionId": id}, nil)
}

func sendControl(ctx context.Context, s *sidecar, connectionID string, message controlMessage) error {
	return s.call(ctx, "connection.send", map[string]any{"connectionId": connectionID, "message": message}, nil)
}

func disconnected(event sidecarEvent, id string) bool {
	if event.Event != "connection.close" && event.Event != "connection.error" {
		return false
	}
	var msg messageEvent
	return json.Unmarshal(event.Params, &msg) == nil && msg.ConnectionID == id
}

func waitAnswer(ctx context.Context, s *sidecar, connectionID, requestID string) (controlMessage, error) {
	return waitPathAnswer(ctx, s, connectionID, requestID, nil)
}
func waitPathAnswer(ctx context.Context, s *sidecar, connectionID, requestID string, p *dataPath) (controlMessage, error) {
	var candidate *bridgeConn
	tried := false
	defer func() {
		if candidate != nil {
			candidate.Close()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return controlMessage{}, ctx.Err()
		case <-s.done:
			return controlMessage{}, s.exitErr
		case event := <-s.events:
			if disconnected(event, connectionID) {
				return controlMessage{}, errors.New("control disconnected")
			}
			if event.Event != "message" {
				continue
			}
			var message messageEvent
			if json.Unmarshal(event.Params, &message) == nil && message.ConnectionID == connectionID && message.Message.V == 1 && message.Message.RequestID == requestID {
				if message.Message.Type == "busy" {
					return controlMessage{}, errors.New("host busy")
				}
				if message.Message.Type == "lan_probe" && p != nil && !tried {
					tried = true
					candidate = p.probeLAN(message.Message)
					continue
				}
				if message.Message.Type != "punch_answer" {
					continue
				}
				if message.Message.LAN {
					if candidate == nil {
						return controlMessage{}, errors.New("unverified LAN path")
					}
					p.useLAN(candidate)
					candidate = nil
				}
				return message.Message, nil
			}
		}
	}
}

func splitList(value string) []string {
	parts := strings.Split(value, ",")
	result := parts[:0]
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			result = append(result, part)
		}
	}
	return result
}
