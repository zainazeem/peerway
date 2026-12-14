package agent

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type joinRequest struct{ ID, Address, URI string }

const joinID = "!join"

// Reserve the loopback listener and persist the recipient's key before sending
// the capability. Retries of this exact pending join use the same local key.
func reserveClient(db *sql.DB, req joinRequest, inv invitation) (routeKeys, error) {
	tx, err := db.Begin()
	if err != nil {
		return routeKeys{}, err
	}
	defer tx.Rollback()
	var seed []byte
	err = tx.QueryRow(`SELECT seed FROM routes JOIN received USING(id)
 WHERE id=? AND address=? AND enrollment=? AND peer IS NULL AND revoked_at IS NULL
 AND (id IN (SELECT id FROM http_clients))=?`, req.ID, req.Address, inv.Enrollment, inv.Kind == "http").Scan(&seed)
	if errors.Is(err, sql.ErrNoRows) {
		seed = make([]byte, 32)
		if _, err = rand.Read(seed); err != nil {
			return routeKeys{}, err
		}
		_, err = tx.Exec("INSERT INTO routes(id,role,address,public,seed) VALUES(?,'client',?,?,?)", req.ID, req.Address, keysFromSeed(seed).PublicKey, seed)
		if err == nil {
			_, err = tx.Exec("INSERT INTO received VALUES(?,?,?,?)", req.ID, inv.Enrollment, inv.Host, inv.Service)
		}
		if err == nil && inv.Kind == "http" {
			_, err = tx.Exec("INSERT INTO http_clients(id) VALUES(?)", req.ID)
		}
	}
	if err != nil || len(seed) != 32 {
		return routeKeys{}, errors.New("route name, invitation or listener already reserved")
	}
	return keysFromSeed(seed), tx.Commit()
}

func redeem(ctx context.Context, db *sql.DB, s *sidecar, req joinRequest) error {
	if !routeName.MatchString(req.ID) || !validAddress("client", req.Address) {
		return errors.New("provide --route and --listen 127.0.0.1:PORT")
	}
	inv, err := readInvite(strings.NewReader(req.URI))
	if err != nil {
		return err
	}
	keys, err := reserveClient(db, req, inv)
	if err != nil {
		return err
	}
	peer, err := enrollPeer(ctx, s, inv, keys)
	if err != nil {
		return err
	}
	res, err := db.Exec("UPDATE routes SET peer=? WHERE id=? AND public=? AND peer IS NULL AND revoked_at IS NULL", peer, req.ID, keys.PublicKey)
	if err != nil {
		return errors.New("could not save host binding, check invitation status on host")
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errors.New("local route removed during enrollment")
	}
	return nil
}
func enrollPeer(ctx context.Context, s *sidecar, inv invitation, keys routeKeys) (string, error) {
	var err error
	var dial struct{ ConnectionID string }
	if err = s.call(ctx, "route.dial", map[string]any{"routeId": joinID, "remotePublicKey": inv.Enrollment, "keyPair": keys}, &dial); err != nil {
		return "", errors.New("enrollment route unreachable, retry the same invitation and listener if still valid")
	}
	defer closeConnection(s, dial.ConnectionID)
	if !time.Now().Before(inv.Expires) {
		return "", errInvalid
	}
	msg := enrollmentFrame{Type: "enroll", Capability: inv.Capability, Kind: inv.Kind}
	err = s.call(ctx, "connection.send", map[string]any{"connectionId": dial.ConnectionID, "message": msg}, nil)
	if err != nil {
		return "", errors.New("enrollment send failed, check invitation status on host")
	}
	for {
		select {
		case <-ctx.Done():
			return "", errors.New("confirmation timed out, check invitation status on host")
		case <-s.done:
			return "", errors.New("enrollment sidecar stopped")
		case e := <-s.events:
			if disconnected(e, dial.ConnectionID) {
				return "", errors.New("enrollment closed, check invitation status on host")
			}
			var ev enrollmentEvent
			if e.Event != "message" || json.Unmarshal(e.Params, &ev) != nil || ev.ID != dial.ConnectionID {
				continue
			}
			if ev.Message.Kind == "" {
				ev.Message.Kind = "tcp"
			}
			if ev.Message.Kind != inv.Kind || ev.Remote != inv.Enrollment || ev.Message.Type != "enrolled" || !validKey(ev.Message.Public) || ev.Message.Public == inv.Enrollment || ev.Message.Public == keys.PublicKey {
				return "", errUnavailable
			}
			return ev.Message.Public, nil
		}
	}
}

// Serialize enrollment over the running agent's node. Only the local OS user
// can access the socket in the private state directory.
func joinListener(ctx context.Context, db *sql.DB, dir string, s *sidecar) (func(), error) {
	path := filepath.Join(dir, "join.sock")
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSocket != 0 {
		if err = os.Remove(path); err != nil {
			return nil, err
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			func() {
				defer c.Close()
				c.SetReadDeadline(time.Now().Add(3 * time.Second))
				var req joinRequest
				if json.NewDecoder(io.LimitReader(c, 8192)).Decode(&req) != nil {
					return
				}
				call, cancel := context.WithTimeout(ctx, 45*time.Second)
				defer cancel()
				reply := ""
				if err := redeem(call, db, s, req); err != nil {
					reply = err.Error()
				}
				c.SetWriteDeadline(time.Now().Add(time.Second))
				json.NewEncoder(c).Encode(reply)
			}()
		}
	}()
	return func() { l.Close(); <-done }, nil
}

func join(ctx context.Context, db *sql.DB, dir, bootstrap string, local bool, req joinRequest) error {
	lock, err := takeLock(dir, "agent")
	if err == nil {
		defer lock.Close()
		s, err := startDHT(ctx, defaultSidecar, bootstrap, local)
		if err != nil {
			return err
		}
		defer s.close()
		call, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		return redeem(call, db, s, req)
	}
	c, err := net.DialTimeout("unix", filepath.Join(dir, "join.sock"), 2*time.Second)
	if err != nil {
		return fmt.Errorf("cannot reach running agent: %w", err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(50 * time.Second))
	if err = json.NewEncoder(c).Encode(req); err != nil {
		return err
	}
	var result string
	if err = json.NewDecoder(c).Decode(&result); err != nil {
		return errors.New("agent unavailable during enrollment")
	}
	if result != "" {
		return errors.New(result)
	}
	return nil
}
