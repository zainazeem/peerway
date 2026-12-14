package agent

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFixedOrigins(t *testing.T) {
	for _, v := range []string{"ftp://site", "https://user@site/", "https://a/abc", "https://a/#", "https://a?test", "https://host:0", "http://a:99999", "http:///path", "http://:80"} {
		if _, err := httpOrigin(v); err == nil {
			t.Errorf("accepted %q", v)
		}
	}
	for _, v := range []string{"http://[::1]:8080", "https://app.example/", "http://127.0.0.1:3000"} {
		if _, err := httpOrigin(v); err != nil {
			t.Errorf("rejected %s: %v", v, err)
		}
	}
	local, _ := url.Parse("http://p-demo.localhost:1234")
	target, _ := url.Parse("https://private.example")
	handler, closeProxy := proxy(local, target, func(context.Context, string, string) (net.Conn, error) {
		t.Error("rejected request reached transport")
		return nil, errors.New("unexpected dial")
	})
	defer closeProxy()
	for _, test := range []struct{ method, uri, host string }{
		{"GET", "/", "127.0.0.1:1234"},
		{"GET", "/", "p-demo.localhost:1235"},
		{"CONNECT", "other.invalid:321", local.Host},
		{"GET", "http://unrelated.invalid/", local.Host},
	} {
		req := httptest.NewRequest(test.method, test.uri, nil)
		req.Host = test.host
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != 421 {
			t.Errorf("unexpected status %d", w.Code)
		}
	}
}

func TestResponseIsolation(t *testing.T) {
	upstream, _ := url.Parse("https://private.example")
	local, _ := url.Parse("http://p-demo.localhost:1234")
	for in, out := range map[string]string{
		"//private.example/aa":                "http://p-demo.localhost:1234/aa",
		"https://private.example/a%2Fb?q=1#f": "http://p-demo.localhost:1234/a%2Fb?q=1#f",
		"https://private.example.other/":      "https://private.example.other/",
		"http://private.example/":             "http://private.example/",
		"https://private.example:123/":        "https://private.example:123/",
		"/login":                              "/login",
	} {
		res := &http.Response{Header: http.Header{
			"Location":   {in},
			"Set-Cookie": {"id=abc; Domain=.private.example; Secure; HttpOnly; SameSite=Lax", "id2=bad; Domain=localhost", "id3=x; Path=/"},
		}}
		adaptResponse(res, upstream, local)
		if got := res.Header.Get("Location"); got != out {
			t.Errorf("%q became %q", in, got)
		}
		if got := strings.Join(res.Header.Values("Set-Cookie"), "|"); got != "id=abc; Secure; HttpOnly; SameSite=Lax|id3=x; Path=/" {
			t.Errorf("cookie adaptation %q", got)
		}
	}
}

func TestServiceInvitation(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "db"))
	if err := addService(db, "Photos", "https://photos.example"); err != nil {
		t.Fatal(err)
	}
	if err := addService(db, "Photos", "https://other.example"); err == nil {
		t.Fatal("retargeted service")
	}
	target, err := targetFor(db, "Photos")
	if err != nil || target != "https://photos.example" {
		t.Fatal("wrong service")
	}
	link, err := createInvite(db, "laptop", target, "Home", "Photos", "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	inv, err := readInvite(strings.NewReader(link))
	if err != nil || inv.Kind != "http" {
		t.Fatal("wrong kind", err)
	}
	peer, _ := randomSecret(32)
	if _, err := claim(db, "laptop", inv.Capability, peer, "tcp"); !errors.Is(err, errUnavailable) {
		t.Fatal("downgraded service")
	}
	if _, err := claim(db, "laptop", inv.Capability, peer, "http"); err != nil {
		t.Fatal(err)
	}
	if browserOrigin("one", "127.0.0.1:9090", "Photos", "Cube") == browserOrigin("two", "127.0.0.1:9090", "Photos", "Cube") {
		t.Fatal("shared origin")
	}
}

func TestReadableShareURLs(t *testing.T) {
	const addr = "127.0.0.1:4242"
	legacy := legacyOrigin("key", addr)
	for _, test := range []struct{ service, host, prefix string }{
		{"Open WebUI", "Cube", "open-webui-on-cube"},
		{" Photos... & Files! ", "Home_Server", "photos-files-on-home-server"},
		{"@a/b:80", "evil.org/#x", "a-b-80-on-evil-org-x"},
		{"📸", "東京", "service-on-host"},
		{strings.Repeat("s", 96), strings.Repeat("h", 96), strings.Repeat("s", 17) + "-on-" + strings.Repeat("h", 17)},
		{"photos", "", "p"},
	} {
		got := browserOrigin("key", addr, test.service, test.host)
		want := strings.Replace(legacy, "http://p-", "http://"+test.prefix+"-", 1)
		if got != want || !IsShareURL(got+"/") {
			t.Errorf("got %q want %q", got, want)
		}
	}
	good := browserOrigin("key", addr, "Photos", "Cube") + "/"
	for _, bad := range []string{good + "?foo", strings.Replace(good, ":4242", ":65536", 1), strings.Replace(good, "photos", "a.b", 1), strings.Replace(good, "cube", "cube@evil", 1), strings.Replace(good, "cube", strings.Repeat("h", 40), 1)} {
		if IsShareURL(bad) {
			t.Errorf("accepted %q", bad)
		}
	}
}
