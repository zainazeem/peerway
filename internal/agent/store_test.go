package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPairAndRevoke(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	db, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := route{ID: "laptop", Role: "client", Address: "127.0.0.1:9901"}
	pub, err := pair(db, a)
	if err != nil {
		t.Fatal(err)
	}
	if routes, err := activeRoutes(db); err != nil || len(routes) != 0 {
		t.Fatal("unbound route activated", err)
	}
	b := route{ID: "phone", Role: "client", Address: "127.0.0.1:9902"}
	other, err := pair(db, b)
	if err != nil || pub == other {
		t.Fatal("pairwise key generation", err)
	}
	h := route{ID: "photos", Role: "host", Address: "echo", Peer: pub}
	hostKey, err := pair(db, h)
	if err != nil {
		t.Fatal(err)
	}
	a.Peer = hostKey
	if key, err := pair(db, a); err != nil || key != pub {
		t.Fatal("client changed", err)
	}
	a.Peer = other
	if _, err := pair(db, a); err == nil {
		t.Fatal("peer replacement allowed")
	}
	b.Peer = hostKey
	if _, err := pair(db, b); err == nil {
		t.Fatal("reused remote key")
	}
	db.Close()
	db, err = openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	routes, err := activeRoutes(db)
	if err != nil || len(routes) != 2 || routes[h.ID].Keys.PublicKey != hostKey || routes[a.ID].Keys.PublicKey != pub {
		t.Fatal("restart did not restore routes", err)
	}
	if err := revoke(db, h.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pair(db, h); err == nil {
		t.Fatal("revoked route reactivated")
	}
	var gone bool
	if err := db.QueryRow("SELECT seed IS NULL FROM routes WHERE id=?", h.ID).Scan(&gone); err != nil || !gone {
		t.Fatal("revoked key remained in database", err)
	}
	routes, err = activeRoutes(db)
	if err != nil || len(routes) != 1 || routes[a.ID].Keys.PublicKey != pub {
		t.Fatal("revocation affected wrong share", err)
	}
	for _, name := range []string{dir, filepath.Join(dir, "routes.db")} {
		info, err := os.Stat(name)
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatal("non-private state", err)
		}
	}
}

func TestPrivateRoutes(t *testing.T) {
	if validAddress("client", "0.0.0.0:9911") || validAddress("host", ":80") {
		t.Fatal("unsafe route")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if db, err := openStore(dir); err == nil {
		db.Close()
		t.Fatal("accepted public directory")
	}
}
