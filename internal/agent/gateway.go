package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	hyerrors "github.com/apernet/hysteria/core/v2/errors"
)

const healthTarget = "health.peerway.internal:443"

var errIdle = errors.New("session idle")

// Keep the listener bound across cold dials and path changes. The first waiting
// connection is held only until its first stream opens. Never replay a stream.
func gateway(ctx context.Context, s *sidecar, r route, servers []string, idle time.Duration) error {
	l, err := net.Listen("tcp4", r.Address)
	if err != nil {
		return err
	}
	fmt.Println("Listening", r.ID, l.Addr())
	ctx, cancel := context.WithCancel(ctx)
	var incoming chan net.Conn
	if r.HTTP {
		incoming = make(chan net.Conn)
		closeProxy, err := browserGateway(ctx, r, l, incoming)
		if err != nil {
			cancel()
			l.Close()
			return err
		}
		defer closeProxy()
	} else {
		incoming = make(chan net.Conn, 32)
		go func() {
			defer close(incoming)
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				select {
				case incoming <- c:
				case <-ctx.Done():
					c.Close()
					return
				}
			}
		}()

	}
	var kick chan struct{}
	if d := s.monitor; d != nil {
		kick = make(chan struct{}, 1)
		d.mu.Lock()
		d.warm[r.ID] = kick
		d.mu.Unlock()
		defer func() { d.mu.Lock(); delete(d.warm, r.ID); d.mu.Unlock() }()
	}
	s.mark(r.ID, "listening")
	var pending net.Conn
	defer func() {
		cancel()
		l.Close()
		if pending != nil {
			pending.Close()
		}
		if !r.HTTP {
			for c := range incoming {
				c.Close()
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-kick:
		case pending = <-incoming:
			if pending == nil {
				return errors.New("listener closed")
			}
		}
		// Reconnect while the session is in use, then return to on-demand dialing.
		until := time.Now().Add(idle)
		failures := 0
		started := time.Now()
		record := func(setup time.Duration, next time.Time) {
			if d := s.monitor; d != nil {
				d.mu.Lock()
				d.timing[r.ID] = dialStats{setup, failures, next}
				d.mu.Unlock()
			}
		}
		for {
			record(0, time.Time{})
			s.mark(r.ID, "connecting")
			connected := false
			network := s.monitor.networkContext()
			sessionCtx, end := context.WithCancel(ctx)
			stop := context.AfterFunc(network, end)
			err := clientSession(sessionCtx, s, r, servers, false, time.Now(), func(session context.Context, client tunnel) error {
				connected = true
				record(time.Since(started), time.Time{})
				s.mark(r.ID, "connected")
				fmt.Println("Session ready", r.ID)
				first := pending
				pending = nil
				return multiplex(session, client, incoming, first, idle)
			})
			stop()
			end()
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, errIdle) {
				s.mark(r.ID, "listening")
				fmt.Println("Session idle", r.ID)
				break
			}
			if connected {
				started = time.Now()
				until = started.Add(idle)
				failures = 0
			} else {
				failures++
			}
			if network.Err() != nil {
				started = time.Now()
				failures = 0
				continue
			}
			delay := retryDelay(failures, s.cooldown(ctx, err))
			s.mark(r.ID, "disconnected")
			fmt.Println("Disconnected", r.ID, err)
			if time.Now().Add(delay).After(until) {
				if pending != nil {
					pending.Close()
					pending = nil
				}
				break
			}
			record(0, time.Now().Add(delay))
			s.mark(r.ID, "reconnecting")
			fmt.Println("Reconnecting", r.ID, "in", delay)
			select {
			case <-ctx.Done():
				return nil
			case <-network.Done():
				started = time.Now()
				failures = 0
			case <-time.After(delay):
			}
		}
	}
}

func multiplex(parent context.Context, client tunnel, incoming <-chan net.Conn, first net.Conn, idle time.Duration) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	failed := make(chan error, 1)
	go func() { failed <- watchData(ctx, client) }()
	timer := time.NewTimer(idle)
	defer timer.Stop()
	active := 0
	finished := make(chan error)
	start := func(c net.Conn) {
		timer.Stop()
		active++
		go func() {
			err := pipeStream(ctx, c, client)
			select {
			case finished <- err:
			case <-ctx.Done():
			}
		}()
	}
	if first != nil {
		start(first)
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return errIdle
		case err := <-failed:
			return err
		case c := <-incoming:
			if c == nil {
				return errors.New("listener stopped")
			}
			start(c)
		case err := <-finished:
			active--
			if err != nil {
				var rejected hyerrors.DialError
				if !errors.As(err, &rejected) {
					return err
				}
				fmt.Println("Target refused stream:", err)
			}
			if active == 0 {
				timer.Reset(idle)
			}
		}
	}
}

func pipeStream(ctx context.Context, local net.Conn, client tunnel) error {
	defer local.Close()
	stop := context.AfterFunc(ctx, func() { local.Close() })
	defer stop()
	remote, err := client.TCP(syntheticTarget)
	if err != nil {
		return err
	}
	defer remote.Close()
	if framed, ok := remote.(*frameConn); ok {
		tcp, ok := local.(*net.TCPConn)
		if !ok {
			return errors.New("expected a TCP listener")
		}
		relayTCP(ctx, tcp, framed)
		return nil
	}
	go func() { io.Copy(remote, local); remote.Close() }()
	io.Copy(local, remote)
	return nil
}

// Probe the encrypted transport without connecting to the configured service.
// The timer covers opening the stream as well as the response.
func watchData(ctx context.Context, client tunnel) error {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		result := make(chan error, 1)
		go func() {
			c, err := client.TCP(healthTarget)
			if err == nil {
				defer c.Close()
				var b [1]byte
				_, err = io.ReadFull(c, b[:])
				if err == nil && b[0] != 1 {
					err = errors.New("unexpected heartbeat")
				}
			}
			result <- err
		}()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
			return errors.New("data heartbeat timed out")
		case err := <-result:
			if err != nil {
				return fmt.Errorf("data heartbeat: %w", err)
			}
		}
	}
}
