package agent

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalControl(t *testing.T) {
	d := &daemon{db: testDB(t, filepath.Join(t.TempDir(), "state"))}
	info := runtimeInfo{Port: 12345, Token: "test-token"}
	h := d.handler(info)
	for _, tc := range []struct {
		method, host, token, origin, body string
		status                            int
	}{
		{"POST", "", "", "-", "{}", 401},
		{"POST", "", "wrong", "-", "{}", 401},
		{"POST", "", "test-token", "", "{}", 403},
		{"POST", "", "test-token", "null", "{}", 403},
		{"POST", "", "test-token", "http://localhost", "{}", 403},
		{"POST", "other.invalid", "test-token", "-", "{}", 403},
		{"OPTIONS", "", "test-token", "-", "{}", 405},
		{"POST", "", "test-token", "-", `{"state":"/tmp"}`, 400},
		{"POST", "", "test-token", "-", "{}{}", 400},
		{"POST", "", "test-token", "-", strings.Repeat(" ", 20000) + "{}", 400},
		{"POST", "", "test-token", "-", "{}", 200},
	} {
		r := httptest.NewRequest(tc.method, "http://127.0.0.1:12345/v1/service/list", strings.NewReader(tc.body))
		if tc.host != "" {
			r.Host = tc.host
		}
		r.Header.Set("Content-Type", "application/json")
		if tc.token != "" {
			r.Header.Set("Authorization", "Bearer "+tc.token)
		}
		if tc.origin != "-" {
			r.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || w.Header().Get("Access-Control-Allow-Origin") != "" || strings.Contains(w.Body.String(), info.Token) {
			t.Fatalf("unexpected control response %d (want %d)", w.Code, tc.status)
		}
	}
}

func TestConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	write := func(s string) {
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("[session]\nidle='10s'\n[dht]\nbootstrap=['127.0.0.1:4000']\n[network]\nstun=['example.com:3478']")
	cfg, err := loadConfig(path, true)
	if err != nil || cfg.validate() != nil || cfg.idle != 10*time.Second || cfg.bootstrap != "127.0.0.1:4000" || len(cfg.stun) != 1 {
		t.Fatal(cfg, err)
	}
	for _, bad := range []string{"[session]\nidle='0s'", "[dht]\nbootstrap=[]", "[network]\nstun=['bad']", "[other]\nkey='unknown'"} {
		write(bad)
		if cfg, err = loadConfig(path, true); err == nil && cfg.validate() == nil {
			t.Fatal("invalid configuration accepted", bad)
		}
	}
}

func TestRuntimeFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "runtime.json")
	if err := os.WriteFile(file, []byte("stale"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := publishRuntime(dir, runtimeInfo{Port: 1, Token: "new"}); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(file)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("unsafe runtime permissions", err)
	}
}

func TestHostMappingLimit(t *testing.T) {
	t.Setenv("PEERWAY_NAT_GROWTH", "")
	dir := filepath.Join(t.TempDir(), "state")
	d := &daemon{db: testDB(t, dir)}
	path := filepath.Join(dir, "config.toml")
	check := func(want int) {
		t.Helper()
		cfg, err := loadConfig(path, false)
		if err != nil {
			t.Fatal(err)
		}
		d.cfg = cfg
		if got, err := d.mappingLimit(); err != nil || got != want {
			t.Fatalf("limit %d, want %d: %v", got, want, err)
		}
	}
	check(384)
	if _, err := d.db.Exec("INSERT INTO host_network VALUES(1,512)"); err != nil {
		t.Fatal(err)
	}
	check(512)
	if err := os.WriteFile(path, []byte("[network]\nmapping_limit=256\n"), 0600); err != nil {
		t.Fatal(err)
	}
	check(256)
	if err := d.setMappingLimit(384); err == nil || !strings.Contains(err.Error(), "configuration") {
		t.Fatal(err)
	}
	for op, want := range map[string]int{"1": 512, "0": 256, "256": 256, "384": 384, "512": 512} {
		t.Setenv("PEERWAY_NAT_GROWTH", op)
		check(want)
	}
	t.Setenv("PEERWAY_NAT_GROWTH", "500")
	if _, err := loadConfig(path, false); err == nil {
		t.Fatal("invalid environment override accepted")
	}
	t.Setenv("PEERWAY_NAT_GROWTH", "")
	if err := os.WriteFile(path, []byte("[network]\nmapping_limit=0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(path, false); err == nil {
		t.Fatal("invalid config accepted")
	}
}

func TestLockNameBoundary(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	file, err := takeLock(dir, "nested/name")
	if err == nil {
		file.Close()
		t.Fatal("opened a nested lock")
	}
	if err := os.Symlink("other.lock", filepath.Join(dir, "agent.lock")); err != nil {
		t.Fatal(err)
	}
	file, err = takeLock(dir, "agent")
	if err == nil {
		file.Close()
		t.Fatal("followed a symlink")
	}
}
