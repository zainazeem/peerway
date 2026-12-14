package main

import (
	"strings"
	"testing"
)

func TestInvitationHandoff(t *testing.T) {
	b := new(Bridge)
	for _, url := range []string{"https://example.org", "peerway://host#value", "peerway://join#" + strings.Repeat("x", 4097)} {
		b.onURL(url)
		if b.TakeInvitation() != "" {
			t.Fatal("unexpected URL accepted")
		}
	}
	const link = "peerway://join#example"
	b.onURL(link)
	if b.TakeInvitation() != link || b.TakeInvitation() != "" {
		t.Fatal("expected one pending link")
	}
}
func TestOpenLocalWebOnly(t *testing.T) {
	const host = "p-0123456789abcdef01234567.localhost"
	if !localWeb.MatchString("http://" + host + ":12345/") {
		t.Fatal("generated host rejected")
	}
	for _, s := range []string{"http://" + host + ".example.org:12345/", "http://127.0.0.1:12345/", "file:///tmp/test", "http://" + host + ":12345/?x"} {
		if localWeb.MatchString(s) {
			t.Fatal("unexpected browser destination")
		}
	}
}
