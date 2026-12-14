package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRecipientIsolation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	d := &daemon{dir: dir, db: testDB(t, dir)}
	d.setNode(nil)
	add := func(r route) string {
		key, err := pair(d.db, r)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	client := route{ID: "local", Role: "client", Address: "127.0.0.1:9321"}
	pub := add(client)
	host := add(route{ID: "other", Role: "host", Address: "echo", Peer: pub})
	client.Peer = host
	add(client)
	add(route{ID: "pending", Role: "client", Address: "127.0.0.1:9322"})
	if _, err := d.db.Exec("INSERT INTO http_clients(id) VALUES('local')"); err != nil {
		t.Fatal(err)
	}
	d.phases["local"] = "listening"
	d.warm["local"] = make(chan struct{}, 1)
	call := func(op, id string) (string, error) {
		return d.execute(context.Background(), "client/"+op, request{ID: id})
	}
	raw, err := call("library", "")
	var lib Library
	if err != nil || json.Unmarshal([]byte(raw), &lib) != nil || len(lib.Shares) != 1 || lib.Shares[0].Endpoint != browserOrigin(pub, client.Address)+"/" || strings.Contains(raw, pub) || strings.Contains(raw, host) {
		t.Fatal("incorrect library", err)
	}
	for _, id := range []string{"pending", "other"} {
		for _, op := range []string{"connect", "remove"} {
			if _, err := call(op, id); err == nil {
				t.Fatal(op, id)
			}
		}
	}
	for range 2 {
		if _, err := call("connect", "local"); err != nil {
			t.Fatal(err)
		}
	}
	if len(d.warm["local"]) != 1 {
		t.Fatal("expected one connection request")
	}
	if _, err := call("remove", "local"); err != nil {
		t.Fatal(err)
	}
	routes, err := activeRoutes(d.db)
	if err != nil || len(routes) != 1 {
		t.Fatal("expected host to be unaffected", err)
	}
	if _, err := call("connect", "local"); err == nil {
		t.Fatal("removed route remained available")
	}
}
func TestPreviewIsDisplayOnly(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "state"))
	link, err := createInvite(db, "demo", "echo", "Home", "Photos", "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	p, err := PreviewInvitation(link)
	if err != nil || p.Host != "Home" || p.Service != "Photos" || p.Kind != "tcp" {
		t.Fatal("preview", err)
	}
	var status string
	if err := db.QueryRow("SELECT status FROM invites WHERE id='demo'").Scan(&status); err != nil || status != "pending" {
		t.Fatal("preview consumed invite")
	}
	if _, err := PreviewInvitation("peerway://join#invalid"); err == nil {
		t.Fatal("invalid link accepted")
	}
}
func TestPrivateReportsOnlyOnDaemonSharedSocket(t *testing.T) {
	for _, addr := range []string{"192.168.1.2:1", "10.1.2.3:1234", "172.16.1.1:1"} {
		if _, err := parseReports([]string{addr}, false, true); err != nil {
			t.Fatal(err)
		}
		if _, err := parseReports([]string{addr}, true, true); err == nil {
			t.Fatal("loopback test escaped")
		}
		if _, err := parseCandidates([]string{addr}, false); err == nil {
			t.Fatal("private punch destination")
		}
	}
	for _, addr := range []string{"127.0.0.1:1", "192.168.1.1:0", "[fc00::1]:1", "169.254.1.1:2"} {
		if _, err := parseReports([]string{addr}, false, true); err == nil {
			t.Fatal("accepted", addr)
		}
	}
}
