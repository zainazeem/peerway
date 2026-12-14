package agent

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testDB(t *testing.T, dir string) *sql.DB {
	t.Helper()
	db, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func issue(t *testing.T, db *sql.DB, id string) invitation {
	t.Helper()
	uri, err := createInvite(db, id, "echo", "Home", "Demo", "Alice", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	inv, err := readInvite(strings.NewReader(uri))
	if err != nil {
		t.Fatal(err)
	}
	return inv
}

func TestConcurrentRedemption(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "host")
	host := testDB(t, dir)
	inv := issue(t, host, "race")
	type outcome struct {
		key, peer string
		err       error
	}
	outcomes := make(chan outcome, 8)
	start := make(chan struct{})
	for i := 0; i < cap(outcomes); i++ {
		db := testDB(t, dir)
		peer, err := randomSecret(32)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			<-start
			key, err := claim(db, "race", inv.Capability, peer, "tcp")
			outcomes <- outcome{key, peer, err}
		}()
	}
	close(start)
	var winner outcome
	wins := 0
	for i := 0; i < cap(outcomes); i++ {
		result := <-outcomes
		if result.err == nil {
			winner = result
			wins++
		} else if !errors.Is(result.err, errUnavailable) {
			t.Fatal(result.err)
		}
	}
	if wins != 1 {
		t.Fatalf("got %d winners", wins)
	}
	routes, err := activeRoutes(host)
	if err != nil || len(routes) != 1 || routes["race"].Peer != winner.peer || routes["race"].Keys.PublicKey != winner.key || winner.key == inv.Enrollment {
		t.Fatal("incorrect route binding", err)
	}
	if _, err := claim(host, "race", inv.Capability, winner.peer, "tcp"); !errors.Is(err, errUnavailable) {
		t.Fatal("replay succeeded")
	}
	var erased bool
	if err := host.QueryRow("SELECT seed IS NULL FROM invites WHERE id='race'").Scan(&erased); err != nil || !erased {
		t.Fatal("temporary seed retained")
	}
}

func TestInviteRollback(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "host"))
	first := issue(t, db, "one")
	second := issue(t, db, "two")
	peer, _ := randomSecret(32)
	if _, err := claim(db, "one", first.Capability, peer, "tcp"); err != nil {
		t.Fatal(err)
	}
	if _, err := claim(db, "two", second.Capability, peer, "tcp"); err == nil {
		t.Fatal("duplicated peer key")
	}
	peer2, _ := randomSecret(32)
	if _, err := claim(db, "two", second.Capability, peer2, "tcp"); err != nil {
		t.Fatal("failed insert consumed invite", err)
	}
}

func TestInvalidInvites(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "host"))
	inv := issue(t, db, "expired")
	peer, _ := randomSecret(32)
	if _, err := db.Exec("UPDATE invites SET expires=0"); err != nil {
		t.Fatal(err)
	}
	if _, err := claim(db, "expired", inv.Capability, peer, "tcp"); !errors.Is(err, errUnavailable) {
		t.Fatal("expired invite accepted before cleanup")
	}
	inv = issue(t, db, "cancel")
	if err := cancelInvite(db, "cancel"); err != nil {
		t.Fatal(err)
	}
	if _, err := claim(db, "cancel", inv.Capability, peer, "tcp"); !errors.Is(err, errUnavailable) {
		t.Fatal("canceled invite accepted")
	}
	for _, raw := range []string{"peerway://join?secret", "peerway://join#e30", strings.Repeat("a", 4097), invitePrefix + inv.Capability} {
		if _, err := readInvite(strings.NewReader(raw)); !errors.Is(err, errInvalid) {
			t.Fatal("malformed URI accepted")
		}
	}
}

func TestQRDoesNotOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing")
	if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeQR(path, "example"); err == nil {
		t.Fatal("overwrote file")
	}
}
