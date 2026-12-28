package agent

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Administrative identities never enter routes or invites. In particular,
// neither service enrollment nor a TCP gateway can activate these keys.
const adminSchema = `
CREATE TABLE IF NOT EXISTS admins(
 id TEXT PRIMARY KEY, role TEXT NOT NULL CHECK(role IN ('host','controller')),
 name TEXT NOT NULL,label TEXT NOT NULL,enrollment TEXT NOT NULL UNIQUE,
 seed BLOB,peer TEXT UNIQUE,digest BLOB UNIQUE, expires INTEGER NOT NULL,
 state TEXT NOT NULL CHECK(state IN ('pending','active','revoked','expired')),
 CHECK((state IN ('pending','active') AND seed IS NOT NULL AND length(seed)=32)
 OR (state IN ('expired','revoked') AND seed IS NULL)),
 CHECK(state!='active' OR peer IS NOT NULL)
);`
const adminPrefix = "peerway://admin#"
const adminEnroll = "!p-"
const adminHost = "!h-"
const adminClient = "!c-"

type ManagedHost struct{ ID, Name, Phase string }

func readAdmin(uri string) (invitation, error) {
	inv, err := parseInvitation(strings.NewReader(uri), adminPrefix)
	if err != nil || !routeName.MatchString(inv.Service) || !strings.HasPrefix(inv.Service, "admin-") {
		return invitation{}, errInvalid
	}
	return inv, nil
}

func (d *daemon) issueAdmin(q request) (string, error) {
	if q.Host == "" {
		q.Host = "Peerway"
	}
	if q.Label == "" {
		q.Label = "Controller"
	}
	if q.Expires == "" {
		q.Expires = "15m"
	}
	ttl, err := time.ParseDuration(q.Expires)
	if err != nil || ttl < time.Second || ttl > 24*time.Hour || !labelOK(q.Host) || !labelOK(q.Label) {
		return "", errors.New("provide a host name, label and lifetime between 1s and 24h")
	}
	seed := make([]byte, 32)
	if _, err = rand.Read(seed); err != nil {
		return "", err
	}
	id, err := randomSecret(12)
	if err != nil {
		return "", err
	}
	cap, err := randomSecret(32)
	if err != nil {
		return "", err
	}
	inv := invitation{1, q.Host, "admin-" + id, "admin", keysFromSeed(seed).PublicKey, cap, time.Now().UTC().Add(ttl).Truncate(time.Millisecond)}
	raw, err := json.Marshal(inv)
	if err != nil {
		return "", err
	}
	_, err = d.db.Exec("INSERT INTO admins(id,role,name,label,enrollment,seed,digest,expires,state) VALUES(?,'host',?,?,?,?,?,?,'pending')", inv.Service, inv.Host, q.Label, inv.Enrollment, seed, capabilityHash(cap), inv.Expires.UnixMilli())
	if err != nil {
		return "", err
	}
	return adminPrefix + base64.RawURLEncoding.EncodeToString(raw), nil
}
func claimAdmin(db *sql.DB, id, cap, peer string) (string, error) {
	if !validKey(cap) || !validKey(peer) {
		return "", errUnavailable
	}
	seed := make([]byte, 32)
	if _, err := rand.Read(seed); err != nil {
		return "", err
	}
	res, err := db.Exec(`UPDATE admins SET seed=?,peer=?,state='active',digest=NULL WHERE id=? AND role='host' AND state='pending' AND digest=? AND expires>CAST(unixepoch('subsec')*1000 AS INTEGER)`, seed, peer, id, capabilityHash(cap))
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", errUnavailable
	}
	return keysFromSeed(seed).PublicKey, nil
}
func (d *daemon) pairAdmin(ctx context.Context, uri string) (string, error) {
	inv, err := readAdmin(uri)
	if err != nil {
		return "", err
	}
	select {
	case d.enrolling <- struct{}{}:
		defer func() { <-d.enrolling }()
	default:
		return "", errors.New("another enrollment is in progress")
	}
	d.mu.RLock()
	s := d.node
	d.mu.RUnlock()
	if s == nil {
		return "", errors.New("agent starting")
	}
	seed := make([]byte, 32)
	if _, err = rand.Read(seed); err != nil {
		return "", err
	}
	_, err = d.db.Exec(`INSERT OR IGNORE INTO admins(id,role,name,label,enrollment,seed,expires,state) VALUES(?,'controller',?,'',?,?,?,'pending')`, inv.Service, inv.Host, inv.Enrollment, seed, inv.Expires.UnixMilli())
	if err != nil {
		return "", err
	}
	if err = d.db.QueryRow("SELECT seed FROM admins WHERE id=? AND name=? AND enrollment=? AND state='pending' AND role='controller'", inv.Service, inv.Host, inv.Enrollment).Scan(&seed); err != nil {
		return "", errors.New("administrator invitation already paired or unavailable")
	}
	call, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	peer, err := enrollPeer(call, s, inv, keysFromSeed(seed))
	if err != nil {
		return "", err
	}
	res, err := d.db.Exec("UPDATE admins SET state='active',peer=? WHERE id=? AND role='controller' AND state='pending' AND enrollment=?", peer, inv.Service, inv.Enrollment)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", errUnavailable
	}
	return inv.Service, nil
}

func (d *daemon) managedHosts() ([]ManagedHost, error) {
	hosts := []ManagedHost{}
	rows, err := d.db.Query("SELECT id,name FROM admins WHERE state='active' AND role='controller' ORDER BY name,id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var h ManagedHost
		if err = rows.Scan(&h.ID, &h.Name); err != nil {
			return nil, err
		}
		d.mu.RLock()
		h.Phase = d.phases[adminClient+h.ID]
		d.mu.RUnlock()
		hosts = append(hosts, h)
	}
	return hosts, rows.Err()
}
func (d *daemon) adminList() (string, error) {
	rows, err := d.db.Query("SELECT id,role,name,label,state,expires FROM admins ORDER BY rowid")
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var id, role, name, label, state string
		var expires int64
		if err := rows.Scan(&id, &role, &name, &label, &state, &expires); err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "%s %s %s %q %q", id, role, state, name, label)
		if state == "pending" {
			fmt.Fprintf(&b, " expires %s", time.UnixMilli(expires).UTC().Format(time.RFC3339))
		}
		b.WriteByte('\n')
	}
	return b.String(), rows.Err()
}
func (d *daemon) dropAdmin(id, role string) error {
	if !routeName.MatchString(id) || !strings.HasPrefix(id, "admin-") {
		return errors.New("invalid administrator ID")
	}
	d.adminMu.Lock()
	res, err := d.db.Exec("UPDATE admins SET state='revoked',seed=NULL,digest=NULL WHERE id=? AND role=? AND state IN ('active','pending')", id, role)
	d.adminMu.Unlock()
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errors.New("no matching administrator pairing or invitation")
	}
	prefixes := []string{adminHost, adminEnroll}
	if role == "controller" {
		prefixes = []string{adminClient}
	}
	for _, prefix := range prefixes {
		if err := waitRouteClosed(d.dir, prefix+id); err != nil {
			return err
		}
	}
	return nil
}
func loadAdmins(db *sql.DB, routes map[string]route) error {
	rows, err := db.Query("SELECT id,role,seed,coalesce(peer,''),state FROM admins WHERE state='active' OR (state='pending' AND role='host')")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, role, peer, state string
		var seed []byte
		if err := rows.Scan(&id, &role, &seed, &peer, &state); err != nil {
			return err
		}
		if !routeName.MatchString(id) || len(seed) != 32 || state == "active" && !validKey(peer) {
			return errors.New("invalid administrator identity")
		}
		prefix := adminHost
		if role == "controller" {
			prefix = adminClient
		} else if state == "pending" {
			prefix = adminEnroll
		}
		routes[prefix+id] = route{ID: prefix + id, Role: prefix, Keys: keysFromSeed(seed), Peer: peer}
	}
	return rows.Err()
}
