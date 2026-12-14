package agent

import (
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	_ "modernc.org/sqlite"
)

type route struct {
	ID, Role, Address, Peer string
	Host, Service           string
	Keys                    routeKeys
	HTTP                    bool
}

var routeName = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")

func openStore(dir string) (*sql.DB, error) {
	path, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(path, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("state directory must be private (0700)")
	}
	file := filepath.Join(path, "routes.db")
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	f.Close()
	info, err = os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("route database must be a private regular file")
	}
	u := url.URL{Scheme: "file", Path: file}
	db, err := sql.Open("sqlite", u.String()+"?_pragma=busy_timeout(5000)&_pragma=secure_delete(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS host_network (
 id INTEGER PRIMARY KEY CHECK(id=1),
 mapping_limit INTEGER NOT NULL CHECK(mapping_limit IN (256,384,512))
 );
 CREATE TABLE IF NOT EXISTS routes (
 id TEXT PRIMARY KEY,
 role TEXT NOT NULL CHECK(role IN ('host','client')),
 address TEXT NOT NULL,
 public TEXT NOT NULL UNIQUE,
 seed BLOB,
 peer TEXT UNIQUE,
 created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
 revoked_at TEXT,
 CHECK ((revoked_at IS NULL AND seed IS NOT NULL AND length(seed)=32) OR (revoked_at IS NOT NULL AND seed IS NULL)),
 CHECK(role='client' OR peer IS NOT NULL)
 );
 CREATE UNIQUE INDEX IF NOT EXISTS active_listener ON routes(address) WHERE role='client' AND revoked_at IS NULL;` + inviteSchema + serviceSchema + adminSchema)
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func validAddress(role, address string) bool {
	if role == "client" {
		ap, err := netip.ParseAddrPort(address)
		return err == nil && ap.Addr() == netip.MustParseAddr("127.0.0.1") && ap.Port() != 0 && ap.String() == address
	}
	if role != "host" {
		return false
	}
	if serviceKind(address) == "http" {
		_, err := httpOrigin(address)
		return err == nil
	}
	if address == "echo" {
		return true
	}
	host, port, err := net.SplitHostPort(address)
	n, e := strconv.ParseUint(port, 10, 16)
	return err == nil && host != "" && e == nil && n > 0 && !strings.ContainsAny(host, " /?#@\\\t\r\n")
}

// Pair is immutable except for binding a pending client to its first host key.
func pair(db *sql.DB, r route) (string, error) {
	if !routeName.MatchString(r.ID) || (r.Peer != "" && !validKey(r.Peer)) || (r.Role == "host" && r.Peer == "") {
		return "", errors.New("provide a route name and a valid peer key (optional for new clients)")
	}
	tx, err := db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var role, address, public, peer string
	var revoked bool
	err = tx.QueryRow("SELECT role,address,public,coalesce(peer,''),revoked_at IS NOT NULL FROM routes WHERE id=?", r.ID).Scan(&role, &address, &public, &peer, &revoked)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if !validAddress(r.Role, r.Address) {
			return "", errors.New("new client needs --listen 127.0.0.1:PORT, new host needs --target HOST:PORT or echo")
		}
		seed := make([]byte, ed25519.SeedSize)
		if _, err = rand.Read(seed); err != nil {
			return "", err
		}
		public = keysFromSeed(seed).PublicKey
		_, err = tx.Exec("INSERT INTO routes(id,role,address,public,seed,peer) VALUES(?,?,?,?,?,nullif(?,''))", r.ID, r.Role, r.Address, public, seed, r.Peer)
	case err != nil:
		return "", err
	case revoked:
		return "", errors.New("revoked route, use a new name and fresh pair of keys")
	case role != r.Role || (r.Address != "" && r.Address != address) || (peer != "" && r.Peer != "" && r.Peer != peer):
		return "", errors.New("route already bound to another role, address or peer")
	case peer == "" && r.Peer != "":
		if public == r.Peer {
			return "", errors.New("cannot pair route to itself")
		}
		_, err = tx.Exec("UPDATE routes SET peer=? WHERE id=? AND peer IS NULL", r.Peer, r.ID)
	}
	if err != nil {
		return "", fmt.Errorf("pair route (use a distinct peer key and listener for each share): %w", err)
	}
	return public, tx.Commit()
}

func revoke(db *sql.DB, id string) error {
	result, err := db.Exec("UPDATE routes SET seed=NULL,revoked_at=CURRENT_TIMESTAMP WHERE id=? AND revoked_at IS NULL", id)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return errors.New("no active route by that name")
	}
	return nil
}

func listRoutes(db *sql.DB, out io.Writer) error {
	rows, err := db.Query(`SELECT id,role,address,public,CASE WHEN revoked_at IS NOT NULL THEN 'revoked' WHEN peer IS NULL THEN 'pending' ELSE 'paired' END,
 coalesce(host,''),coalesce(service,''),id IN (SELECT id FROM http_clients) FROM routes LEFT JOIN received USING(id) ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, role, address, pub, status, host, service string
		var isHTTP bool
		if err := rows.Scan(&id, &role, &address, &pub, &status, &host, &service, &isHTTP); err != nil {
			return err
		}
		if isHTTP {
			address = browserOrigin(pub, address, service, host) + "/"
		}
		if host != "" {
			fmt.Fprintf(out, "%s %s %s %s %s %q %q\n", id, role, address, status, pub, host, service)
		} else {
			fmt.Fprintln(out, id, role, address, status, pub)
		}
	}
	return rows.Err()
}

func activeRoutes(db *sql.DB) (map[string]route, error) {
	rows, err := db.Query(`SELECT id,role,address,public,seed,peer,id IN (SELECT id FROM http_clients),
 coalesce(host,''),coalesce(service,'') FROM routes LEFT JOIN received USING(id)
 WHERE revoked_at IS NULL AND peer IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]route)
	for rows.Next() {
		var r route
		var seed []byte
		var public string
		if err := rows.Scan(&r.ID, &r.Role, &r.Address, &public, &seed, &r.Peer, &r.HTTP, &r.Host, &r.Service); err != nil {
			return nil, err
		}
		if len(seed) != ed25519.SeedSize || !validKey(r.Peer) || !validAddress(r.Role, r.Address) || !routeName.MatchString(r.ID) {
			return nil, errors.New("invalid stored route")
		}
		r.Keys = keysFromSeed(seed)
		if r.Keys.PublicKey != public {
			return nil, errors.New("stored route key mismatch")
		}
		result[r.ID] = r
	}
	return result, rows.Err()
}
