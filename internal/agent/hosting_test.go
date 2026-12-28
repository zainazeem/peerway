package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalHosting(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "mac")
	db := testDB(t, dir)
	d := &daemon{db: db, dir: dir}
	d.setNode(nil)
	token, err := randomSecret(32)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(nil)
	info := runtimeInfo{Port: server.Listener.Addr().(*net.TCPAddr).Port, Token: token}
	server.Config.Handler = d.handler(info)
	server.Start()
	defer server.Close()
	b, _ := json.Marshal(info)
	if err := os.WriteFile(filepath.Join(dir, "runtime.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	h := LocalHost{State: dir}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	snapshot := func() Hosting { t.Helper(); s, err := h.Snapshot(); check(err); return s }
	const target = "http://127.0.0.1:3000"
	check(h.Add("Dev", "http", target))
	if err := h.Add("Wrong", "tcp", target); err == nil {
		t.Fatal("protocol mismatch accepted")
	}
	if _, err := h.Invite("Dev", target+"1", "Home", "Alice", "1h"); err == nil {
		t.Fatal("stale target accepted")
	}
	create := func(label string) CreatedInvitation {
		inv, err := h.Invite("Dev", target, "Home", label, "1h")
		check(err)
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(inv.QR, "data:image/png;base64,"))
		check(err)
		_, err = png.Decode(bytes.NewReader(raw))
		check(err)
		return inv
	}
	canceled := create("Cancel")
	if err := h.Delete("Dev", target); err == nil {
		t.Fatal("removed with live invitation")
	}
	check(h.Cancel(canceled.ID))
	if len(snapshot().Invitations) != 0 {
		t.Fatal("still pending")
	}
	var ids []string
	for _, label := range []string{"Alice", "Bob"} {
		issued := create(label)
		inv, err := readInvite(strings.NewReader(issued.Link))
		check(err)
		remote, err := randomSecret(32)
		check(err)
		_, err = claim(db, issued.ID, inv.Capability, remote, "http")
		check(err)
		ids = append(ids, issued.ID)
		data, err := d.hosting()
		check(err)
		for _, secret := range []string{remote, inv.Capability, inv.Enrollment, token, issued.Link} {
			if strings.Contains(data, secret) {
				t.Fatal("secret in dashboard")
			}
		}
	}
	if len(snapshot().Shares) != 2 || h.Delete("Dev", target) == nil {
		t.Fatal("live grants")
	}
	check(h.Revoke(ids[0]))
	if s := snapshot(); len(s.Shares) != 1 || s.Shares[0].Label != "Bob" {
		t.Fatal("unrelated grant changed")
	}
	check(h.Revoke(ids[1]))
	check(h.Delete("Dev", target))
	if len(snapshot().Services) != 0 {
		t.Fatal("still registered")
	}
	peer, err := randomSecret(32)
	check(err)
	_, err = pair(db, route{ID: "inbound", Role: "client", Address: "127.0.0.1:4321", Peer: peer})
	check(err)
	if len(snapshot().Shares) != 0 || h.Revoke("inbound") == nil {
		t.Fatal("host operations reached a received share")
	}
}
func TestTargetProbe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "HEAD" || r.URL.Path != "/" {
			t.Error("unexpected probe")
		}
		http.Redirect(w, r, "/next", http.StatusFound)
	}))
	defer srv.Close()
	for _, tc := range []struct{ target, want string }{{srv.URL, "HTTP 302"}, {srv.Listener.Addr().String(), "TCP connection succeeded"}} {
		result, err := testTarget(context.Background(), tc.target)
		if err != nil || !strings.Contains(result, tc.want) {
			t.Fatal(result, err)
		}
	}
	for _, bad := range []string{"echo", fmt.Sprintf("%s/path", srv.URL), "localhost:0", "http://user:pass@localhost"} {
		if _, err := testTarget(context.Background(), bad); err == nil {
			t.Fatal("accepted invalid target")
		}
	}
}

func TestProbeAuthority(t *testing.T) {
	d := &daemon{db: testDB(t, filepath.Join(t.TempDir(), "state"))}
	hits := make(chan string, 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits <- r.Method
		http.Redirect(w, r, "/unexpected", http.StatusFound)
	}))
	defer srv.Close()
	probe := func(q request) error {
		_, err := d.execute(context.Background(), "host/test", q)
		return err
	}
	if err := addService(d.db, "Demo", srv.URL); err != nil {
		t.Fatal(err)
	}
	if err := probe(request{Name: "Demo", Target: srv.URL}); err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || <-hits != "HEAD" {
		t.Fatal("expected exactly one HEAD request")
	}
	for _, q := range []request{{Target: srv.URL}, {Name: "Unknown", Target: srv.URL}, {Name: "Demo", Target: srv.URL + "/"}, {Name: "Demo"}} {
		if probe(q) == nil {
			t.Errorf("accepted an unbound probe for %q", q.Name)
		}
	}
	if _, err := (LocalHost{controller: true}).Test("http", srv.URL); err == nil {
		t.Fatal("controller preview accepted")
	}
	if len(hits) != 0 {
		t.Fatal("unbound request reached service")
	}
	// The Mac's local form still supports Test before Save without a daemon.
	local := LocalHost{State: t.TempDir()}
	if _, err := local.Test("http", srv.URL); err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || <-hits != "HEAD" {
		t.Fatal("unexpected preview request")
	}
	addr := srv.Listener.Addr().String()
	if err := addService(d.db, "Tcp", addr); err != nil {
		t.Fatal(err)
	}
	if err := probe(request{Name: "Tcp", Target: addr}); err != nil {
		t.Fatal(err)
	}
	if err := probe(request{Name: "Demo", Target: addr}); err == nil {
		t.Fatal("mismatched TCP target accepted")
	}
	if _, err := local.Test("tcp", addr); err != nil {
		t.Fatal(err)
	}
}
