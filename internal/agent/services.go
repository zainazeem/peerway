package agent

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
)

// Existing Phase 1/2 routes remain TCP unless explicitly enrolled as HTTP.
// Named services are immutable so a new target cannot silently change a grant.
const serviceSchema = `
CREATE TABLE IF NOT EXISTS services(
 name TEXT PRIMARY KEY,
 kind TEXT NOT NULL CHECK(kind IN ('http','tcp')),
 target TEXT NOT NULL,
 created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS http_clients(
 id TEXT PRIMARY KEY REFERENCES routes(id)
);
`

func serviceKind(target string) string {
	if strings.Contains(target, "://") {
		return "http"
	}
	return "tcp"
}

func addService(db *sql.DB, name, target string) error {
	if !labelOK(name) || !validAddress("host", target) {
		return errors.New("provide a service name and a fixed HTTP(S) origin, TCP address or echo")
	}
	_, err := db.Exec("INSERT INTO services(name,kind,target) VALUES(?,?,?)", name, serviceKind(target), target)
	return err
}

func targetFor(db *sql.DB, name string) (string, error) {
	var target string
	err := db.QueryRow("SELECT target FROM services WHERE name=?", name).Scan(&target)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("unknown service, add it first or specify --target")
	}
	return target, err
}

func listServices(db *sql.DB, out io.Writer) error {
	rows, err := db.Query("SELECT name,kind,target FROM services ORDER BY name")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name, kind, target string
		if err := rows.Scan(&name, &kind, &target); err != nil {
			return err
		}
		fmt.Fprintf(out, "%q %s %s\n", name, kind, target)
	}
	return rows.Err()
}

func shareURL(db *sql.DB, id string) (string, error) {
	var public, address, service, host string
	err := db.QueryRow(`SELECT public,address,coalesce(service,''),coalesce(host,'') FROM routes JOIN http_clients USING(id) LEFT JOIN received USING(id)
 WHERE id=? AND role='client' AND peer IS NOT NULL AND revoked_at IS NULL`, id).Scan(&public, &address, &service, &host)
	if err != nil {
		return "", errors.New("no paired HTTP share with that name")
	}
	return browserOrigin(public, address, service, host) + "/", nil
}

func httpAddress(db *sql.DB, id string) (string, error) {
	var addr string
	err := db.QueryRow("SELECT address FROM routes JOIN http_clients USING(id) WHERE id=?", id).Scan(&addr)
	if !errors.Is(err, sql.ErrNoRows) {
		return addr, err
	}
	for i := 0; i < 10; i++ {
		v4, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return "", err
		}
		addr = v4.Addr().String()
		_, port, _ := net.SplitHostPort(addr)
		v6, err := net.Listen("tcp6", net.JoinHostPort("::1", port))
		v4.Close()
		if err != nil {
			continue
		}
		v6.Close()
		var available bool
		err = db.QueryRow("SELECT NOT EXISTS(SELECT 1 FROM routes WHERE role='client' AND address=? AND revoked_at IS NULL)", addr).Scan(&available)
		if err != nil {
			return "", err
		}
		if available {
			return addr, nil
		}
	}
	return "", errors.New("no available dual loopback port")
}

func tcpEndpoint(db *sql.DB, id string) (string, error) {
	var addr string
	err := db.QueryRow(`SELECT address FROM routes WHERE id=? AND role='client'
 AND peer IS NOT NULL AND revoked_at IS NULL AND id NOT IN (SELECT id FROM http_clients)`, id).Scan(&addr)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("no paired TCP share with that name")
	}
	return addr, err
}

// Check local availability before sending a one-use invitation. Keep the
// original port on retries, even if the first attempt never reached the host.
func tcpAddress(db *sql.DB, id, requested string) (string, error) {
	const auto = "127.0.0.1:0"
	if requested != auto && !validAddress("client", requested) {
		return "", errors.New("TCP shares require --listen 127.0.0.1:PORT (0 selects a free port)")
	}
	var saved string
	err := db.QueryRow("SELECT address FROM routes WHERE id=? AND role='client' AND revoked_at IS NULL", id).Scan(&saved)
	if err == nil && requested == auto {
		requested = saved
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	for i := 0; i < 10; i++ {
		l, err := net.Listen("tcp4", requested)
		if err != nil {
			return "", fmt.Errorf("TCP listener unavailable: %w", err)
		}
		addr := l.Addr().String()
		l.Close()
		var taken bool
		err = db.QueryRow("SELECT EXISTS(SELECT 1 FROM routes WHERE role='client' AND id!=? AND address=? AND revoked_at IS NULL)", id, addr).Scan(&taken)
		if err != nil {
			return "", err
		}
		if !taken {
			return addr, nil
		}
		if requested != auto {
			break
		}
	}
	return "", errors.New("TCP listener reserved for another route")
}
