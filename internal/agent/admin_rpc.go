package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"strings"
	"time"
)

type adminFrame struct {
	Type   string   `json:"type"`
	Nonce  string   `json:"nonce"`
	Op     string   `json:"op,omitempty"`
	Args   request  `json:"args,omitempty"`
	Result response `json:"result,omitempty"`
}
type adminEvent struct {
	ID     string     `json:"connectionId"`
	Remote string     `json:"remotePublicKey"`
	Frame  adminFrame `json:"message"`
}
type adminCall struct {
	ctx   context.Context
	frame adminFrame
	reply chan response
}

// New remotely configured services must terminate on the host itself.
// The controller cannot use tests as an arbitrary network dialer.
func loopbackTarget(target string) bool {
	if !validAddress("host", target) || target == "echo" {
		return false
	}
	host, _, _ := net.SplitHostPort(target)
	if serviceKind(target) == "http" {
		u, err := httpOrigin(target)
		if err != nil {
			return false
		}
		host = u.Hostname()
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Zone() == "" && ip.IsLoopback()
}

func (d *daemon) authorizedOperation(ctx context.Context, id, peer, op string, q request) (string, error) {
	d.adminMu.Lock()
	defer d.adminMu.Unlock()
	var ok bool
	if err := d.db.QueryRow("SELECT EXISTS(SELECT 1 FROM admins WHERE id=? AND role='host' AND peer=? AND state='active')", id, peer).Scan(&ok); err != nil || !ok {
		return "", errors.New("controller unavailable")
	}
	switch op {
	case "host/mapping-limit", "host/list", "host/delete", "host/revoke", "invite/cancel":
	case "host/update":
		if !loopbackTarget(q.Replacement) {
			return "", errors.New("use a loopback IP on the remote host, such as 127.0.0.1")
		}
	case "service/add":
		if !loopbackTarget(q.Target) {
			return "", errors.New("use a loopback IP on the remote host, such as 127.0.0.1")
		}
	case "host/test":
		target, err := targetFor(d.db, q.Name)
		if err != nil || target != q.Target {
			return "", errors.New("save the service before testing it on the remote host")
		}
	case "invite/create":
		if q.Target == "" || !strings.HasPrefix(q.ID, "share-") || !routeName.MatchString(q.ID) {
			return "", errors.New("invalid service invitation")
		}
	default:
		return "", errors.New("operation unavailable to controllers")
	}
	return d.execute(ctx, op, q)
}

func sendAdmin(ctx context.Context, s *sidecar, id string, frame adminFrame) error {
	return s.call(ctx, "connection.send", map[string]any{"connectionId": id, "message": frame}, nil)
}
func (d *daemon) serveAdmin(ctx context.Context, s *sidecar, r route) error {
	if err := s.call(ctx, "route.listen", map[string]any{"routeId": r.ID, "keyPair": r.Keys, "allowedRemotePublicKey": r.Peer}, nil); err != nil {
		return err
	}
	s.mark(r.ID, "announced")
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-s.done:
			return s.exitErr
		case event := <-s.events:
			if event.Event != "message" {
				continue
			}
			var ev adminEvent
			if json.Unmarshal(event.Params, &ev) != nil || ev.ID == "" || ev.Remote != r.Peer || ev.Frame.Type != "admin.request.v1" || !validKey(ev.Frame.Nonce) {
				continue
			}
			call, cancel := context.WithTimeout(ctx, 15*time.Second)
			out, err := d.authorizedOperation(call, strings.TrimPrefix(r.ID, adminHost), ev.Remote, ev.Frame.Op, ev.Frame.Args)
			answer := adminFrame{Type: "admin.reply.v1", Nonce: ev.Frame.Nonce}
			if err != nil {
				answer.Result.Error = err.Error()
			} else {
				answer.Result.Output = out
			}
			if raw, _ := json.Marshal(answer); len(raw) > 64000 {
				answer.Result = response{Error: "host response exceeds the management frame limit"}
			}
			if err := sendAdmin(call, s, ev.ID, answer); err != nil {
				closeConnection(s, ev.ID)
			}
			cancel()
		}
	}
}

func (d *daemon) remoteCall(ctx context.Context, id, op string, q request) (string, error) {
	// The database commit can precede the next 200 ms worker refresh.
	// Wait only for registration, never retry a dispatched operation.
	var ch chan adminCall
	deadline := time.Now().Add(3 * time.Second)
	for ch == nil {
		var active bool
		if err := d.db.QueryRow("SELECT EXISTS(SELECT 1 FROM admins WHERE id=? AND role='controller' AND state='active')", id).Scan(&active); err != nil || !active {
			return "", errors.New("pairing unavailable")
		}
		d.mu.RLock()
		ch = d.controllers[id]
		d.mu.RUnlock()
		if ch != nil {
			break
		}
		if time.Now().After(deadline) {
			return "", errors.New("controller starting")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	nonce, err := randomSecret(32)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 48*time.Second)
	defer cancel()
	call := adminCall{ctx, adminFrame{Type: "admin.request.v1", Nonce: nonce, Op: op, Args: q}, make(chan response, 1)}
	select {
	case ch <- call:
	case <-ctx.Done():
		return "", errors.New("controller unavailable")
	}
	select {
	case res := <-call.reply:
		if res.Error != "" {
			return "", errors.New(res.Error)
		}
		return res.Output, nil
	case <-ctx.Done():
		return "", errors.New("host timed out. Check the current state before retrying")
	}
}

// One serialized, on-demand Noise session per paired host. A lost response
// never causes automatic re-execution of a mutation.
func (d *daemon) controlHost(ctx context.Context, s *sidecar, r route) error {
	id := strings.TrimPrefix(r.ID, adminClient)
	calls := make(chan adminCall)
	d.mu.Lock()
	d.controllers[id] = calls
	d.mu.Unlock()
	defer func() { d.mu.Lock(); delete(d.controllers, id); d.mu.Unlock() }()
	var conn string
	idle := time.NewTimer(time.Minute)
	defer idle.Stop()
	reset := func() {
		if conn != "" {
			closeConnection(s, conn)
			conn = ""
		}
		s.mark(r.ID, "ready")
	}
	defer func() {
		if conn != "" {
			closeConnection(s, conn)
		}
	}()
	s.mark(r.ID, "ready")
	network := d.networkContext()
	var retryAt time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-s.done:
			return s.exitErr
		case <-network.Done():
			reset()
			network = d.networkContext()
			retryAt = time.Time{}
		case <-idle.C:
			reset()
		case ev := <-s.events:
			if conn != "" && disconnected(ev, conn) {
				reset()
			}
		case call := <-calls:
			op, cancel := context.WithCancel(call.ctx)
			stop := context.AfterFunc(ctx, cancel)
			stopNetwork := context.AfterFunc(network, cancel)
			if conn == "" {
				s.mark(r.ID, "connecting")
				if delay := time.Until(retryAt); delay > 0 {
					select {
					case <-time.After(delay):
					case <-op.Done():
					}
				}
				id, err := s.dialRoute(op, r)
				if err != nil || id == "" {
					retryAt = time.Now().Add(s.cooldown(op, err))
					stopNetwork()
					stop()
					cancel()
					s.mark(r.ID, "disconnected")
					call.reply <- response{Error: "cannot reach host. Check the network and controller access"}
					continue
				}
				conn = id
				s.mark(r.ID, "connected")
			}
			res, err := adminExchange(op, s, conn, r.Peer, call.frame)
			stopNetwork()
			stop()
			cancel()
			if err != nil {
				reset()
				res = response{Error: "connection lost. Check the current state before retrying"}
			}
			idle.Reset(time.Minute)
			call.reply <- res
		}
	}
}
func adminExchange(ctx context.Context, s *sidecar, conn, peer string, frame adminFrame) (response, error) {
	ctx, cancel := context.WithTimeout(ctx, 17*time.Second)
	defer cancel()
	if err := sendAdmin(ctx, s, conn, frame); err != nil {
		return response{}, err
	}
	for {
		select {
		case <-ctx.Done():
			return response{}, ctx.Err()
		case <-s.done:
			return response{}, s.exitErr
		case e := <-s.events:
			if disconnected(e, conn) {
				return response{}, errors.New("disconnected")
			}
			var ev adminEvent
			if e.Event == "message" && json.Unmarshal(e.Params, &ev) == nil && ev.ID == conn && ev.Remote == peer && ev.Frame.Type == "admin.reply.v1" && ev.Frame.Nonce == frame.Nonce {
				return ev.Frame.Result, nil
			}
		}
	}
}
