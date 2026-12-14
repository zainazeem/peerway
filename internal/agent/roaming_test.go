package agent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Run under make paths, using the fixture's isolated loopback DHT.
func TestRoamingDialCleanup(t *testing.T) {
	bootstrap := os.Getenv("PEERWAY_TEST_BOOTSTRAP")
	if bootstrap == "" {
		t.Skip("run make paths for the loopback bootstrap")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	script, err := filepath.Abs("../../sidecar/hyperdht-sidecar.mjs")
	check(err)
	node := func() *sidecar {
		s, err := startNode(ctx, script, bootstrap, true, true)
		check(err)
		t.Cleanup(s.close)
		return s
	}
	host, client := node(), node()
	key := func() routeKeys {
		var seed [32]byte
		_, err := rand.Read(seed[:])
		check(err)
		return keysFromSeed(seed[:])
	}
	listen := func(id string) route {
		h, c := key(), key()
		check(host.call(ctx, "route.listen", map[string]any{"routeId": id, "keyPair": h, "allowedRemotePublicKey": c.PublicKey}, nil))
		return route{ID: id, Keys: c, Peer: h.PublicKey}
	}
	message := func(s *sidecar) string {
		for {
			select {
			case <-ctx.Done():
				t.Fatal("timed out waiting for connection confirmation")
			case e := <-s.events:
				if e.Event == "message" {
					var m messageEvent
					check(json.Unmarshal(e.Params, &m))
					return m.ConnectionID
				}
			}
		}
	}
	dial := func(r route, generation int, wantReuse bool) string {
		t.Helper()
		var res struct {
			ConnectionID string
			Reused       bool
		}
		check(client.call(ctx, "route.dial", map[string]any{"routeId": r.ID, "keyPair": r.Keys, "remotePublicKey": r.Peer, "generation": generation}, &res))
		if res.Reused != wantReuse {
			t.Fatalf("%s generation %d reuse=%v, want %v", r.ID, generation, res.Reused, wantReuse)
		}
		// An ordered round trip ensures the preceding ticket has arrived.
		check(sendControl(ctx, client, res.ConnectionID, controlMessage{Type: "ping"}))
		check(sendControl(ctx, host, message(host), controlMessage{Type: "pong"}))
		if message(client) != res.ConnectionID {
			t.Fatal("wrong connection")
		}
		return res.ConnectionID
	}
	a, b := listen("first"), listen("second")
	closeConnection(client, dial(a, 1, false))
	dial(b, 1, false)
	// A network change can cancel a dial just after the sidecar opened it.
	client.cancelDial(b.ID)
	dial(a, 2, false)
	dial(b, 2, true)
	// Actual removal must still discard the hint.
	check(client.call(ctx, "route.close", map[string]any{"routeId": b.ID}, nil))
	dial(b, 2, false)
}
