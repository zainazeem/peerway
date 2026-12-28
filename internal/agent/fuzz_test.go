package agent

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func FuzzInvitation(f *testing.F) {
	key := strings.Repeat("A", 43)
	for _, kind := range []string{"admin", "http", "tcp", "unknown"} {
		raw, _ := json.Marshal(invitation{Version: 1, Kind: kind, Service: "photos", Host: "home", Enrollment: key, Capability: key, Expires: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)})
		f.Add(raw)
	}
	f.Add([]byte("{"))
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > maxInvite {
			return
		}
		payload := base64.RawURLEncoding.EncodeToString(raw)
		service, sErr := readInvite(strings.NewReader(invitePrefix + payload))
		admin, aErr := readAdmin(adminPrefix + payload)
		if sErr == nil && (aErr == nil || service.Kind != "tcp" && service.Kind != "http") || aErr == nil && admin.Kind != "admin" {
			t.Fatal("invitation roles overlapped")
		}
	})
}

func FuzzConfig(f *testing.F) {
	f.Add("[network]\nmapping_limit=384")
	f.Add("[session]\nidle='-1s'")
	f.Add("[dht]\nbootstrap=[]")
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 4096 {
			return
		}
		cfg, err := decodeConfig(strings.NewReader(input), "test", nodeConfig{idle: time.Minute})
		if err == nil && (cfg.idle <= 0 || cfg.mappingLimit != 0 && !validMappingLimit(cfg.mappingLimit)) {
			t.Fatal("invalid config accepted")
		}
	})
}

func FuzzControlJSON(f *testing.F) {
	f.Add(`{"id":"example"}`)
	f.Add(`{} {}`)
	f.Add(`{"unknown":1}`)
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 4096 {
			return
		}
		var q request
		if decodeJSON(strings.NewReader(input), &q) == nil && decodeJSON(strings.NewReader(input+" {}"), &q) == nil {
			t.Fatal("accepted trailing request")
		}
	})
}

type frameInput struct {
	net.Conn
	data *bytes.Reader
}

func (c frameInput) Read(b []byte) (int, error) { return c.data.Read(b) }
func FuzzTCPFrame(f *testing.F) {
	f.Add([]byte{0, 1, 'a', 0, 0})
	f.Add([]byte{255, 255})
	f.Add([]byte{0, 2, 'a'})
	f.Fuzz(func(t *testing.T, input []byte) {
		if len(input) > 2*maxTCPFrame {
			return
		}
		c := frameConn{Conn: frameInput{data: bytes.NewReader(input)}}
		output, err := io.ReadAll(&c)
		if len(output) > len(input) || err == nil && !c.readEOF {
			t.Fatal("invalid frame termination")
		}
	})
}
