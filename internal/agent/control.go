package agent

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"sort"
	"strings"
	"time"
)

// Operations are data only. In particular, paths, shell commands and browser
// launches are never accepted from the control API.
type request struct {
	MappingLimit int    `json:"mappingLimit,omitempty"`
	ID           string `json:"id,omitempty"`
	Name         string `json:"name,omitempty"`
	Replacement  string `json:"replacement,omitempty"`
	Target       string `json:"target,omitempty"`
	Host         string `json:"host,omitempty"`
	Label        string `json:"label,omitempty"`
	Expires      string `json:"expires,omitempty"`
	URI          string `json:"uri,omitempty"`
	Listen       string `json:"listen,omitempty"`
}
type response struct {
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
}

func (d *daemon) handler(info runtimeInfo) http.Handler {
	secret := []byte("Bearer " + info.Token)
	host := fmt.Sprintf("127.0.0.1:%d", info.Port)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		fail := func(status int, msg string) { w.WriteHeader(status); json.NewEncoder(w).Encode(response{Error: msg}) }
		if _, present := r.Header["Origin"]; present || r.Host != host {
			fail(403, "local requests only")
			return
		}
		if len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), secret) != 1 {
			fail(401, "authentication required")
			return
		}
		if r.Method != "POST" {
			fail(405, "POST required")
			return
		}
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" {
			fail(415, "application/json required")
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/v1/") || r.URL.RawQuery != "" {
			fail(404, "unknown operation")
			return
		}
		var req request
		if decodeJSON(http.MaxBytesReader(w, r.Body, 16384), &req) != nil {
			fail(400, "invalid command body")
			return
		}
		output, err := d.execute(r.Context(), strings.TrimPrefix(r.URL.Path, "/v1/"), req)
		if err != nil {
			fail(400, err.Error())
			return
		}
		json.NewEncoder(w).Encode(response{Output: output})
	})
}

func (d *daemon) status(ctx context.Context, detail bool) (string, error) {
	d.mu.RLock()
	s := d.node
	phases := make([]string, 0, len(d.phases))
	for id, phase := range d.phases {
		phases = append(phases, id+" "+phase)
	}
	d.mu.RUnlock()
	if s == nil {
		return "", errors.New("DHT sidecar starting or restarting")
	}
	var state struct {
		Online, Bootstrapped      bool
		Connections, MappingLimit int
	}
	check, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := s.call(check, "status.get", nil, &state); err != nil {
		return "", errors.New("DHT sidecar unavailable")
	}
	var out strings.Builder
	fmt.Fprintf(&out, "peerwayd %s · uptime %s\nDHT online=%t bootstrapped=%t connections=%d\n", version, time.Since(d.started).Round(time.Second), state.Online, state.Bootstrapped, state.Connections)
	if detail {
		fmt.Fprintf(&out, "Host NAT socket limit %d\n", state.MappingLimit)
		var services, shares, pending int
		err := d.db.QueryRow(`SELECT (SELECT count(*) FROM services),
  (SELECT count(*) FROM routes WHERE revoked_at IS NULL AND peer IS NOT NULL),
  (SELECT count(*) FROM invites WHERE status='pending')`).Scan(&services, &shares, &pending)
		if err != nil {
			return "", errors.New("state database unavailable")
		}
		network := "public"
		if d.cfg.bootstrap != "" {
			network = "custom"
		}
		if d.cfg.local {
			network = "loopback"
		}
		fmt.Fprintf(&out, "SQLite ready · %d services · %d shares · %d pending invites\nNetwork %s · idle %s · %d STUN servers\n", services, shares, pending, network, d.cfg.idle, len(d.cfg.stun))
	}
	sort.Strings(phases)
	for _, line := range phases {
		fmt.Fprintln(&out, line)
	}
	return out.String(), nil
}

func (d *daemon) execute(ctx context.Context, op string, q request) (string, error) {
	var out strings.Builder
	var err error
	// Serialize target lookup and invitation issuance with service removal.
	if op == "service/add" || op == "host/update" || op == "host/delete" || op == "invite/create" {
		d.serviceMu.Lock()
		defer d.serviceMu.Unlock()
	}
	switch op {
	case "admin/invite":
		return d.issueAdmin(q)
	case "admin/list":
		return d.adminList()
	case "admin/pair":
		return d.pairAdmin(ctx, q.URI)
	case "admin/revoke":
		return "", d.dropAdmin(q.ID, "host")
	case "admin/forget":
		return "", d.dropAdmin(q.ID, "controller")
	case "host/mapping-limit":
		return "", d.setMappingLimit(q.MappingLimit)
	case "host/list":
		return d.hosting()
	case "host/test":
		// Treat the supplied target only as a stale-selection check. Both
		// local API clients and remote controllers probe the stored destination.
		target, err := targetFor(d.db, q.Name)
		if err != nil || target != q.Target {
			return "", errors.New("save the service before testing it on the host")
		}
		return testTarget(ctx, target)
	case "host/delete", "host/update":
		return "", d.changeService(q, op == "host/update")
	case "host/revoke":
		var ok bool
		if err := d.db.QueryRow("SELECT EXISTS(SELECT 1 FROM routes WHERE id=? AND role='host' AND revoked_at IS NULL)", q.ID).Scan(&ok); err != nil || !ok {
			return "", errors.New("unknown active host share")
		}
		return "", revokeAndWait(d.db, d.dir, q.ID)
	case "client/library":
		return d.library(ctx)
	case "client/remove", "client/connect":
		return "", d.clientAction(op, q.ID)
	case "status", "diagnostics":
		return d.status(ctx, op == "diagnostics")
	case "service/add":
		err = addService(d.db, q.Name, q.Target)
		if err == nil {
			fmt.Fprintln(&out, "Added", q.Name)
		}
	case "service/list":
		err = listServices(d.db, &out)
	case "share/list":
		err = listRoutes(d.db, &out)
	case "share/revoke":
		err = revokeAndWait(d.db, d.dir, q.ID)
		if err == nil {
			fmt.Fprintln(&out, "Revoked", q.ID)
		}
	case "share/url":
		return shareURL(d.db, q.ID)
	case "share/endpoint":
		return tcpEndpoint(d.db, q.ID)
	case "invite/list":
		err = listInvites(d.db, &out)
	case "invite/cancel":
		err = cancelInvite(d.db, q.ID)
		if err == nil {
			fmt.Fprintln(&out, "Canceled", q.ID)
		}
	case "invite/create":
		target, e := targetFor(d.db, q.Name)
		if e != nil {
			return "", e
		}
		if q.Target != "" && q.Target != target {
			return "", errors.New("service target changed. Review the current service before sharing")
		}
		if q.ID == "" {
			id, e := randomSecret(9)
			if e != nil {
				return "", e
			}
			q.ID = "share-" + id
		}
		if q.Host == "" {
			q.Host = "Peerway"
		}
		if q.Expires == "" {
			q.Expires = "24h"
		}
		ttl, e := time.ParseDuration(q.Expires)
		if e != nil {
			return "", errors.New("invalid invitation duration")
		}
		return createInvite(d.db, q.ID, target, q.Host, q.Name, q.Label, ttl)
	case "join":
		return d.accept(ctx, q)
	default:
		if rest, ok := strings.CutPrefix(op, "remote/"); ok {
			id, method, found := strings.Cut(rest, "/")
			if found && routeName.MatchString(id) {
				return d.remoteCall(ctx, id, method, q)
			}
		}
		return "", errors.New("unknown operation")
	}
	return out.String(), err
}

func (d *daemon) accept(ctx context.Context, q request) (string, error) {
	inv, err := readInvite(strings.NewReader(q.URI))
	if err != nil {
		return "", err
	}
	if !routeName.MatchString(q.ID) {
		return "", errors.New("valid --route required")
	}
	select {
	case d.enrolling <- struct{}{}:
		defer func() { <-d.enrolling }()
	default:
		return "", errors.New("enrollment already in progress")
	}
	if inv.Kind == "tcp" {
		q.Listen, err = tcpAddress(d.db, q.ID, q.Listen)
	} else if q.Listen == "" {
		q.Listen, err = httpAddress(d.db, q.ID)
	}
	if err != nil {
		return "", err
	}
	d.mu.RLock()
	s := d.node
	d.mu.RUnlock()
	if s == nil {
		return "", errors.New("DHT sidecar restarting")
	}
	call, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err = redeem(call, d.db, s, joinRequest{q.ID, q.Listen, q.URI}); err != nil {
		return "", err
	}
	if inv.Kind == "http" {
		return shareURL(d.db, q.ID)
	}
	return tcpEndpoint(d.db, q.ID)
}
