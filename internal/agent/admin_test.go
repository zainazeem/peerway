package agent

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAdminBoundaries(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	d := &daemon{dir: dir, db: testDB(t, dir), started: time.Now()}
	link, err := d.issueAdmin(request{Host: "NAS"})
	if err != nil {
		t.Fatal(err)
	}
	inv, err := readAdmin(link)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = readInvite(strings.NewReader(strings.Replace(link, adminPrefix, invitePrefix, 1))); err == nil {
		t.Fatal("admin accepted as service")
	}
	if _, err = readAdmin(strings.Replace(link, adminPrefix, invitePrefix, 1)); err == nil {
		t.Fatal("invalid prefix accepted")
	}
	peer, _ := randomSecret(32)
	other, _ := randomSecret(32)
	if _, err = claimAdmin(d.db, inv.Service, other, peer); err == nil {
		t.Fatal("invalid capability")
	}
	if _, err = claimAdmin(d.db, inv.Service, inv.Capability, peer); err != nil {
		t.Fatal(err)
	}
	if _, err = claimAdmin(d.db, inv.Service, inv.Capability, other); err == nil {
		t.Fatal("replayed admin invite")
	}
	check := func(key, op string, q request) error {
		_, err := d.authorizedOperation(context.Background(), inv.Service, key, op, q)
		return err
	}
	if check(other, "host/list", request{}) == nil {
		t.Fatal("unrelated peer accepted")
	}
	if err = check(peer, "host/list", request{}); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"admin/invite", "admin/list", "admin/pair", "admin/forget", "admin/revoke", "client/library", "share/revoke", "diagnostics", "join", "remote/other/host/list", "unknown"} {
		if check(peer, op, request{}) == nil {
			t.Fatal("unwanted remote operation", op)
		}
	}
	for _, v := range []string{"http://10.0.0.1", "example.test:443", "echo", "http://127.0.0.1@192.168.1.1", "169.254.1.1:80"} {
		if check(peer, "service/add", request{Target: v}) == nil || check(peer, "host/update", request{Replacement: v}) == nil {
			t.Fatal("accepted non-local service", v)
		}
		if loopbackTarget(v) {
			t.Fatal(v)
		}
	}
	if !loopbackTarget("[::1]:3000") || !loopbackTarget("https://127.0.0.1:9443") {
		t.Fatal("loopback rejected")
	}
	if err = d.dropAdmin(inv.Service, "host"); err != nil {
		t.Fatal(err)
	}
	if check(peer, "host/list", request{}) == nil {
		t.Fatal("revoked controller accepted")
	}
	var clear bool
	if err = d.db.QueryRow("SELECT digest IS NULL AND seed IS NULL FROM admins WHERE id=?", inv.Service).Scan(&clear); err != nil || !clear {
		t.Fatal("admin secrets retained")
	}
}
func TestAdminExpiryAndCancel(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	d := &daemon{dir: dir, db: testDB(t, dir)}
	for _, cancel := range []bool{false, true} {
		uri, err := d.issueAdmin(request{})
		if err != nil {
			t.Fatal(err)
		}
		inv, err := readAdmin(uri)
		if err != nil {
			t.Fatal(err)
		}
		if cancel {
			err = d.dropAdmin(inv.Service, "host")
		} else {
			_, err = d.db.Exec("UPDATE admins SET expires=0 WHERE id=?", inv.Service)
		}
		if err != nil {
			t.Fatal(err)
		}
		peer, _ := randomSecret(32)
		if _, err = claimAdmin(d.db, inv.Service, inv.Capability, peer); err == nil {
			t.Fatal("expired or canceled invitation accepted")
		}
	}
}

func TestDropAdminRejectsMalformedStoredID(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	d := &daemon{dir: dir, db: testDB(t, dir)}
	link, err := d.issueAdmin(request{Host: "NAS"})
	if err != nil {
		t.Fatal(err)
	}
	inv, err := readAdmin(link)
	if err != nil {
		t.Fatal(err)
	}
	const invalid = "admin-bad name"
	if _, err = d.db.Exec("UPDATE admins SET id=? WHERE id=?", invalid, inv.Service); err != nil {
		t.Fatal(err)
	}
	if err = d.dropAdmin(invalid, "host"); err == nil {
		t.Fatal("malformed administrator ID accepted")
	}
	var state string
	if err = d.db.QueryRow("SELECT state FROM admins WHERE id=?", invalid).Scan(&state); err != nil || state != "pending" {
		t.Fatal("invalid request changed state", state, err)
	}
}
