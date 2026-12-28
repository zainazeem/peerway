package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

func isAgentCommand(command string) bool {
	switch command {
	case "pair", "agent", "revoke", "list", "invite", "invites", "cancel", "join", "inspect", "qr", "service", "services", "url", "open", "endpoint":
		return true
	}
	return false
}

func agentCommand(ctx context.Context, role, command string, args []string) error {
	if command == "service" {
		if len(args) == 0 || args[0] != "add" {
			return errors.New("usage: service add --name NAME --target URL")
		}
		args = args[1:]
	}
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	kind := fs.String("kind", "", "service type (tcp or http, inferred by default)")
	name := fs.String("name", "", "fixed service name")
	host := fs.String("host", "Peerway", "display name")
	service := fs.String("service", "TCP", "service name")
	label := fs.String("label", "", "private recipient label")
	ttl := fs.Duration("expires", 24*time.Hour, "invitation lifetime")
	qr := fs.String("qr", "", "write new private PNG file")
	if command == "join" || command == "inspect" || command == "qr" {
		fs.SetOutput(io.Discard)
	}
	state := fs.String("state", ".peerway/phase1", "private state directory")
	id := fs.String("route", "", "local share name")
	peer := fs.String("peer", "", "other endpoint's route public key")
	var address string
	if role == "client" {
		fs.StringVar(&address, "listen", "", "127.0.0.1:PORT")
	} else {
		fs.StringVar(&address, "target", "", "fixed TCP target or echo")
	}
	local := fs.Bool("local", false, "test on loopback with a local DHT bootstrap")
	bootstrap := fs.String("dht-bootstrap", "", "override DHT bootstrap servers")
	idle := fs.Duration("idle", 5*time.Minute, "close data sessions with no active streams after this interval")
	if err := fs.Parse(args); err != nil {
		if command == "join" || command == "inspect" || command == "qr" {
			return errors.New("read invitation from stdin, check flags")
		}
		return err
	}
	if *kind != "" && command != "service" {
		return errors.New("--kind applies only to service add")
	}
	if fs.NArg() != 0 || *idle <= 0 {
		return errors.New("unexpected arguments or invalid idle duration")
	}
	var uri string
	var httpShare bool
	if command == "join" || command == "inspect" || command == "qr" {
		b, err := io.ReadAll(io.LimitReader(os.Stdin, maxInvite+1))
		if err != nil || len(b) > maxInvite {
			return errInvalid
		}
		uri = strings.TrimSpace(string(b))
		inv, err := readInvite(strings.NewReader(uri))
		if err != nil {
			return err
		}
		httpShare = inv.Kind == "http"
		if command == "inspect" {
			fmt.Printf("Host %q, service %q, %s, expires %s. Labels are unverified. Direct peers see each other’s IP addresses.\n", inv.Host, inv.Service, strings.ToUpper(inv.Kind), inv.Expires.UTC().Format(time.RFC3339))
			return nil
		}
		if command == "qr" {
			return writeQR(*qr, uri)
		}
	}
	db, err := openStore(*state)
	if err != nil {
		return err
	}
	defer db.Close()
	switch command {
	case "service":
		if role != "host" {
			return errors.New("use hybrid-host service add")
		}
		if *kind != "" && *kind != serviceKind(address) {
			return errors.New("--kind must match the fixed target (tcp for HOST:PORT, http for HTTP(S) origins)")
		}
		return addService(db, *name, address)
	case "services":
		return listServices(db, os.Stdout)
	case "endpoint":
		endpoint, err := tcpEndpoint(db, *id)
		if err != nil {
			return err
		}
		fmt.Println(endpoint)
		return nil
	case "url", "open":
		link, err := shareURL(db, *id)
		if err != nil {
			return err
		}
		fmt.Println(link)
		if command == "open" {
			tool := "xdg-open"
			if runtime.GOOS == "darwin" {
				tool = "open"
			}
			return exec.Command(tool, link).Run()
		}
		return nil
	case "invite":
		if role != "host" {
			return errors.New("use hybrid-host invite")
		}
		if address == "" {
			address, err = targetFor(db, *service)
			if err != nil {
				return err
			}
		}
		link, err := createInvite(db, *id, address, *host, *service, *label, *ttl)
		if err != nil {
			return err
		}
		if *qr != "" {
			if err = writeQR(*qr, link); err != nil {
				_ = cancelInvite(db, *id)
				return err
			}
		}
		fmt.Println(link)
		return nil
	case "invites":
		return listInvites(db, os.Stdout)
	case "cancel":
		return cancelInvite(db, *id)
	case "join":
		if role != "client" {
			return errors.New("use hybrid-client join")
		}
		if !httpShare {
			address, err = tcpAddress(db, *id, address)
			if err != nil {
				return err
			}
		}
		if httpShare && address == "" {
			address, err = httpAddress(db, *id)
			if err != nil {
				return err
			}
		}
		if err := join(ctx, db, *state, *bootstrap, *local, joinRequest{*id, address, uri}); err != nil {
			return err
		}
		if httpShare {
			address, err = shareURL(db, *id)
			if err != nil {
				return err
			}
		}
		fmt.Println("Paired", *id, address)
		return nil
	case "list":
		return listRoutes(db, os.Stdout)
	case "pair":
		pub, err := pair(db, route{ID: *id, Role: role, Address: address, Peer: *peer})
		if err == nil {
			fmt.Println(pub)
		}
		return err
	case "revoke":
		if err := revokeAndWait(db, *state, *id); err != nil {
			return err
		}
		fmt.Println("Revoked", *id)
		return nil
	}
	lock, err := takeLock(*state, "agent")
	if err != nil {
		return fmt.Errorf("cannot acquire agent lock: %w", err)
	}
	defer lock.Close()
	return supervise(ctx, db, *state, nodeConfig{script: defaultSidecar, bootstrap: *bootstrap, local: *local, idle: *idle, stun: splitList(defaultSTUN)}, nil)
}

func revokeAndWait(db *sql.DB, state, id string) error {
	if !routeName.MatchString(id) {
		return errors.New("valid --route required")
	}
	if err := revoke(db, id); err != nil {
		return err
	}
	return waitRouteClosed(state, id)
}
func waitRouteClosed(state, id string) error {
	// An active worker holds this lock until its session and route are closed.
	deadline := time.Now().Add(10 * time.Second)
	for {
		lock, err := takeLock(state, "route-"+id)
		if err == nil {
			lock.Close()

			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("revoked in database, shutdown unconfirmed: %w", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func supervise(ctx context.Context, db *sql.DB, dir string, cfg nodeConfig, d *daemon) error {
	for ctx.Err() == nil {
		err := runNode(ctx, db, dir, cfg, d)
		if ctx.Err() != nil {
			break
		}
		if d != nil {
			d.logger.Warn("restarting DHT and restoring routes", "error", err)
		} else {
			fmt.Println("Restarting DHT and restoring routes:", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(2 * time.Second):
		}
	}
	return nil
}

func takeLock(dir, name string) (*os.File, error) {
	// Lock names are single components, including the internal @ and ! prefixes.
	if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
		return nil, errors.New("invalid lock name")
	}
	f, err := os.OpenFile(filepath.Join(dir, name+".lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

type worker struct {
	cancel context.CancelFunc
	events chan sidecarEvent
	done   chan struct{}
}

// One event router and one Bare process serve every local share. Only the
// sidecar assigns routeId, outside the peer-supplied control frame.
func runNode(parent context.Context, db *sql.DB, dir string, cfg nodeConfig, d *daemon) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	s, err := startNode(ctx, cfg.script, cfg.bootstrap, cfg.local, d != nil)
	if err != nil {
		return err
	}
	joinView := &sidecar{s.sidecarProcess, make(chan sidecarEvent, 64)}
	if d == nil {
		closeListener, err := joinListener(ctx, db, dir, joinView)
		if err != nil {
			s.close()
			return err
		}
		defer closeListener()
	} else {
		s.monitor = d
		if err := d.activateNode(ctx, joinView); err != nil {
			s.close()
			return err
		}
		defer d.setNode(nil)
	}
	workers := map[string]*worker{}
	defer func() {
		cancel()
		s.close()
		for _, w := range workers {
			<-w.done
		}
	}()
	servers := cfg.stun
	if cfg.local {
		servers = nil
	}
	var version, changes int64 = -1, -1
	var expiry sql.NullInt64
	refresh := func() error {
		var current int64
		if err := db.QueryRow("PRAGMA data_version").Scan(&current); err != nil {
			return err
		}
		for id, w := range workers {
			select {
			case <-w.done:
				delete(workers, id)
				version = -1
			default:
			}
		}
		var total int64
		if err := db.QueryRow("SELECT total_changes()").Scan(&total); err != nil {
			return err
		}
		if current == version && total == changes && (!expiry.Valid || time.Now().UnixMilli() < expiry.Int64) {
			return nil
		}
		version = current
		changes = total
		if err := expireInvites(db); err != nil {
			return err
		}
		if _, err := db.Exec("UPDATE admins SET state='expired',seed=NULL,digest=NULL WHERE state='pending' AND expires<=?", time.Now().UnixMilli()); err != nil {
			return err
		}
		if err := db.QueryRow("SELECT min(expires) FROM (SELECT expires FROM invites WHERE status='pending' UNION ALL SELECT expires FROM admins WHERE state='pending')").Scan(&expiry); err != nil {
			return err
		}
		routes, err := activeRoutes(db)
		if err != nil {
			return err
		}
		if err := loadInvites(db, routes); err != nil {
			return err
		}
		if d != nil {
			if err := loadAdmins(db, routes); err != nil {
				return err
			}
		}
		for id, w := range workers {
			if _, ok := routes[id]; !ok {
				w.cancel()
			}
		}
		for id, r := range routes {
			if workers[id] != nil {
				continue
			}
			lock, err := takeLock(dir, "route-"+id)
			if err != nil {
				version = -1
				continue
			}
			// Recheck under the lock so a concurrent revoke cannot resurrect a route.
			var enabled bool
			if r.Role == adminHost || r.Role == adminClient || r.Role == adminEnroll {
				state := "active"
				if r.Role == adminEnroll {
					state = "pending"
				}
				err = db.QueryRow("SELECT state=? FROM admins WHERE id=?", state, id[len(r.Role):]).Scan(&enabled)
			} else if r.Role == "invite" {
				err = db.QueryRow("SELECT status='pending' FROM invites WHERE id=?", id[1:]).Scan(&enabled)
			} else {
				err = db.QueryRow("SELECT revoked_at IS NULL FROM routes WHERE id=?", id).Scan(&enabled)
			}
			if err != nil || !enabled {
				lock.Close()
				if err != nil {
					return err
				}
				continue
			}
			job, stop := context.WithCancel(ctx)
			w := &worker{stop, make(chan sidecarEvent, 64), make(chan struct{})}
			workers[id] = w
			go func() {
				defer close(w.done)
				defer lock.Close()
				defer stop()
				view := &sidecar{s.sidecarProcess, w.events}
				view.mark(id, "starting")
				defer view.mark(id, "")
				var err error
				if r.Role == adminHost {
					err = d.serveAdmin(job, view, r)
				} else if r.Role == adminClient {
					err = d.controlHost(job, view, r)
				} else if r.Role == "invite" || r.Role == adminEnroll {
					err = enrollHost(job, db, view, r)
				} else {
					err = serveRoute(job, view, r, servers, cfg.idle)
				}
				if ctx.Err() == nil {
					clean, end := context.WithTimeout(context.Background(), 4*time.Second)
					closeErr := s.call(clean, "route.close", map[string]any{"routeId": id}, nil)
					end()
					if closeErr != nil {
						cancel()
						<-s.done
					}
				}
				if job.Err() == nil && err != nil {
					view.mark(id, "failed")
					if d != nil {
						d.logger.Error("route failed", "route", id, "error", err)
					} else {
						fmt.Println("Route", id, "failed:", err)
					}
					select {
					case <-job.Done():
					case <-time.After(3 * time.Second):
					}
				}
				if d == nil {
					fmt.Println("Closed route", id)
				}
			}()
		}
		return nil
	}
	if err = refresh(); err != nil {
		return err
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.done:
			return s.exitErr
		case <-ticker.C:
			if err = refresh(); err != nil {
				return err
			}
		case e := <-s.events:
			var meta struct {
				RouteID string `json:"routeId"`
			}
			if json.Unmarshal(e.Params, &meta) != nil {
				continue
			}
			if meta.RouteID == joinID {
				select {
				case joinView.events <- e:
				default:
					return errors.New("join event queue full")
				}
				continue
			}
			if w := workers[meta.RouteID]; w != nil {
				select {
				case w.events <- e:
				default:
					w.cancel()
				}
			}
		}
	}
}

func serveRoute(ctx context.Context, s *sidecar, r route, servers []string, idle time.Duration) error {
	if r.Role == "client" {
		return gateway(ctx, s, r, servers, idle)
	}
	target := r.Address
	if target == "echo" {
		addr, closeEcho, err := startEcho()
		if err != nil {
			return err
		}
		defer closeEcho()
		target = addr
	}
	return hostRoute(ctx, s, r, target, servers)
}
