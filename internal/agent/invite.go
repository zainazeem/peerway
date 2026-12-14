package agent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode"

	qrcode "github.com/skip2/go-qrcode"
)

const invitePrefix = "peerway://join#"
const maxInvite = 4096

var errInvalid = errors.New("invalid or expired Peerway invitation")
var errUnavailable = errors.New("invitation unavailable, expired, canceled or already used")

type invitation struct {
	Version    int       `json:"version"`
	Host       string    `json:"host"`
	Service    string    `json:"service"`
	Kind       string    `json:"kind"`
	Enrollment string    `json:"enrollmentPublicKey"`
	Capability string    `json:"capability"`
	Expires    time.Time `json:"expiresAt"`
}

func labelOK(s string) bool {
	return len(s) > 0 && len(s) <= 96 && strings.TrimSpace(s) != "" && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

func readInvite(reader io.Reader) (invitation, error) {
	return parseInvitation(reader, invitePrefix)
}
func parseInvitation(reader io.Reader, prefix string) (invitation, error) {
	var inv invitation
	data, err := io.ReadAll(io.LimitReader(reader, maxInvite+1))
	if err != nil || len(data) > maxInvite {
		return inv, errInvalid
	}
	value, ok := strings.CutPrefix(strings.TrimSpace(string(data)), prefix)
	raw, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if !ok || err != nil || base64.RawURLEncoding.EncodeToString(raw) != value || json.Unmarshal(raw, &inv) != nil || inv.Version != 1 || (prefix == invitePrefix && inv.Kind != "tcp" && inv.Kind != "http" || prefix == adminPrefix && inv.Kind != "admin") || !labelOK(inv.Host) || !labelOK(inv.Service) || !validKey(inv.Capability) || !validKey(inv.Enrollment) || !time.Now().Before(inv.Expires) {
		return invitation{}, errInvalid
	}
	return inv, nil
}

func capabilityHash(capability string) []byte {
	b, _ := base64.RawURLEncoding.DecodeString(capability)
	sum := sha256.Sum256(b)
	return sum[:]
}

const inviteSchema = `
CREATE TABLE IF NOT EXISTS invites(
 id TEXT PRIMARY KEY,
 target TEXT NOT NULL,
 host TEXT NOT NULL,
 service TEXT NOT NULL,
 label TEXT NOT NULL,
 enrollment TEXT NOT NULL UNIQUE,
 seed BLOB,
 digest BLOB NOT NULL UNIQUE,
 expires INTEGER NOT NULL,
 status TEXT NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','used','expired','canceled')),
 CHECK((status='pending' AND seed IS NOT NULL AND length(seed)=32) OR (status!='pending' AND seed IS NULL))
);
CREATE INDEX IF NOT EXISTS pending_expiry ON invites(expires) WHERE status='pending';
CREATE TABLE IF NOT EXISTS received(
 id TEXT PRIMARY KEY REFERENCES routes(id),
 enrollment TEXT NOT NULL UNIQUE,
 host TEXT NOT NULL,
 service TEXT NOT NULL
);
CREATE TRIGGER IF NOT EXISTS reserve_invite BEFORE INSERT ON invites
 WHEN EXISTS(SELECT 1 FROM routes WHERE id=NEW.id)
 BEGIN SELECT RAISE(ABORT,'route name already in use'); END;
CREATE TRIGGER IF NOT EXISTS reserve_route BEFORE INSERT ON routes
 WHEN EXISTS(SELECT 1 FROM invites WHERE id=NEW.id AND status!='used')
 BEGIN SELECT RAISE(ABORT,'name reserved for invitation'); END;
`

func createInvite(db *sql.DB, id, target, host, service, label string, ttl time.Duration) (string, error) {
	if !routeName.MatchString(id) || !validAddress("host", target) || !labelOK(host) || !labelOK(service) || (label != "" && !labelOK(label)) || ttl < time.Second {
		return "", errors.New("provide --route, --target, printable names and expiry of at least one second")
	}
	seed := make([]byte, 32)
	if _, err := rand.Read(seed); err != nil {
		return "", err
	}
	cap, err := randomSecret(32)
	if err != nil {
		return "", err
	}
	inv := invitation{1, host, service, serviceKind(target), keysFromSeed(seed).PublicKey, cap, time.Now().UTC().Add(ttl).Truncate(time.Millisecond)}
	data, err := json.Marshal(inv)
	if err != nil {
		return "", err
	}
	_, err = db.Exec("INSERT INTO invites(id,target,host,service,label,enrollment,seed,digest,expires) VALUES(?,?,?,?,?,?,?,?,?)", id, target, host, service, label, inv.Enrollment, seed, capabilityHash(cap), inv.Expires.UnixMilli())
	if err != nil {
		return "", err
	}
	return invitePrefix + base64.RawURLEncoding.EncodeToString(data), nil
}

func writeQR(path, uri string) error {
	png, err := qrcode.Encode(uri, qrcode.Medium, 768)
	if err != nil {
		return errors.New("failed to encode invitation")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(png)
	return errors.Join(err, f.Close())
}

func cancelInvite(db *sql.DB, id string) error {
	res, err := db.Exec("UPDATE invites SET seed=NULL,status='canceled' WHERE id=? AND status='pending'", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errUnavailable
	}
	return nil
}

func expireInvites(db *sql.DB) error {
	_, err := db.Exec("UPDATE invites SET seed=NULL,status='expired' WHERE status='pending' AND expires<=?", time.Now().UnixMilli())
	return err
}

func listInvites(db *sql.DB, out io.Writer) error {
	if err := expireInvites(db); err != nil {
		return err
	}
	rows, err := db.Query("SELECT id,status,expires,service,label FROM invites ORDER BY expires")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, status, service, label string
		var expiry int64
		if err = rows.Scan(&id, &status, &expiry, &service, &label); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s %s %s %q %q\n", id, status, time.UnixMilli(expiry).UTC().Format(time.RFC3339), service, label)
	}
	return rows.Err()
}

// Claim and route insertion must commit together. Only the Noise-authenticated
// identity from the sidecar is eligible, never a key supplied in a frame.
func claim(db *sql.DB, id, capability, remote, kind string) (string, error) {
	if !validKey(remote) || !validKey(capability) {
		return "", errUnavailable
	}
	tx, err := db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var target string
	err = tx.QueryRow(`UPDATE invites SET status='used',seed=NULL
 WHERE id=? AND status='pending' AND digest=? AND expires>CAST(unixepoch('subsec')*1000 AS INTEGER)
 RETURNING target`, id, capabilityHash(capability)).Scan(&target)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errUnavailable
	}
	if err != nil {
		return "", err
	}
	if kind == "" {
		kind = "tcp"
	} // Original enrollment clients only supported TCP.
	if serviceKind(target) != kind {
		return "", errUnavailable
	}
	seed := make([]byte, 32)
	if _, err = rand.Read(seed); err != nil {
		return "", err
	}
	pub := keysFromSeed(seed).PublicKey
	_, err = tx.Exec("INSERT INTO routes(id,role,address,public,seed,peer) VALUES(?,'host',?,?,?,?)", id, target, pub, seed, remote)
	if err != nil {
		return "", err
	}
	return pub, tx.Commit()
}

func loadInvites(db *sql.DB, routes map[string]route) error {
	rows, err := db.Query("SELECT id,seed FROM invites WHERE status='pending'")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var seed []byte
		if err := rows.Scan(&id, &seed); err != nil {
			return err
		}
		if !routeName.MatchString(id) || len(seed) != 32 {
			return errors.New("invalid stored invitation")
		}
		routes["@"+id] = route{ID: "@" + id, Role: "invite", Keys: keysFromSeed(seed)}
	}
	return rows.Err()
}

type enrollmentFrame struct {
	Kind       string `json:"kind,omitempty"`
	Type       string `json:"type"`
	Capability string `json:"capability,omitempty"`
	Public     string `json:"public,omitempty"`
}
type enrollmentEvent struct {
	ID      string          `json:"connectionId"`
	Remote  string          `json:"remotePublicKey"`
	Message enrollmentFrame `json:"message"`
}

func enrollHost(ctx context.Context, db *sql.DB, s *sidecar, r route) error {
	if err := s.call(ctx, "enrollment.listen", map[string]any{"routeId": r.ID, "keyPair": r.Keys}, nil); err != nil {
		return err
	}
	s.mark(r.ID, "enrolling")
	fmt.Println("Invitation ready", r.ID[1:])
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-s.done:
			return s.exitErr
		case e := <-s.events:
			var ev enrollmentEvent
			if e.Event != "message" || json.Unmarshal(e.Params, &ev) != nil || ev.ID == "" {
				continue
			}
			if ev.Message.Type != "enroll" {
				closeConnection(s, ev.ID)
				continue
			}
			var pub string
			err := errUnavailable
			if r.Role == adminEnroll {
				if ev.Message.Kind == "admin" {
					pub, err = claimAdmin(db, r.ID[len(adminEnroll):], ev.Message.Capability, ev.Remote)
				}
			} else {
				pub, err = claim(db, r.ID[1:], ev.Message.Capability, ev.Remote, ev.Message.Kind)
			}
			reply := enrollmentFrame{Type: "denied"}
			if err == nil {
				reply = enrollmentFrame{Type: "enrolled", Public: pub, Kind: ev.Message.Kind}
			}
			// A committed claim removes this worker on the next database refresh.
			// Complete the single reply before the worker closes its temporary route.
			send, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			sendErr := s.call(send, "connection.send", map[string]any{"connectionId": ev.ID, "message": reply}, nil)
			cancel()
			if err == nil {
				if sendErr != nil {
					return errors.New("invitation used, confirmation delivery uncertain")
				}
				fmt.Println("Invitation redeemed", r.ID[1:])
				return nil
			}
			closeConnection(s, ev.ID)
		}
	}
}
