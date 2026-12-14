package agent

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"time"
)

// Ask the kernel which IPv4 source it would use. Connecting a UDP socket
// performs a route lookup only. No packets or local addresses are published.
func primarySource() netip.Addr {
	c, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 9})
	if err != nil {
		return netip.Addr{}
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
}

type sourceTracker struct{ current, pending netip.Addr }

func (t *sourceTracker) changed(next netip.Addr) bool {
	if !next.IsValid() || next == t.current {
		t.pending = netip.Addr{}
		return false
	}
	if !t.current.IsValid() {
		t.current = next
		return false
	}
	if next != t.pending {
		t.pending = next
		return false
	}
	t.current = next
	t.pending = netip.Addr{}
	return true
}

func (d *daemon) watchNetwork(ctx context.Context) {
	tracker := sourceTracker{current: primarySource()}
	timer := time.NewTicker(500 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if !tracker.changed(primarySource()) {
				continue
			}
			d.logger.Info("IPv4 route changed")
			d.mu.Lock()
			d.rotateNetwork()
			d.mu.Unlock()
		}
	}
}

// Caller holds mu. Listeners and durable identities outlive the path.
func (d *daemon) rotateNetwork() {
	if d.endNetwork != nil {
		d.endNetwork()
	}
	d.network, d.endNetwork = context.WithCancel(context.Background())
	d.generation++
	d.nextDial = time.Time{}
}
func (d *daemon) networkContext() context.Context {
	if d == nil {
		return context.Background()
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.network == nil {
		return context.Background()
	}
	return d.network
}

// Stagger concurrent route attempts without holding a lock over any I/O.
func (d *daemon) dialSlot(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if d == nil || d.cfg.local {
		return nil
	}
	d.mu.Lock()
	now := time.Now()
	slot := d.nextDial
	if slot.Before(now) {
		slot = now
	}
	d.nextDial = slot.Add(180 * time.Millisecond)
	d.mu.Unlock()
	if delay := time.Until(slot); delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return ctx.Err()
}

func retryDelay(failures int, cooldown time.Duration) time.Duration {
	if failures == 0 {
		return 250 * time.Millisecond
	}
	if cooldown > 0 {
		return cooldown
	}
	return min(750*time.Millisecond<<min(failures-1, 6), 30*time.Second)
}

// Cooldown applies to randomized punches, not every direct connection.
// HyperDHT remains responsible for enforcing its own limits.
func (s *sidecar) cooldown(ctx context.Context, err error) time.Duration {
	if err == nil || !strings.Contains(err.Error(), "HOLEPUNCH_ABORTED") {
		return 0
	}
	call, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var state struct{ RetryMS int }
	if s.call(call, "status.get", nil, &state) == nil && state.RetryMS > 0 {
		return min(30*time.Second, time.Duration(state.RetryMS)*time.Millisecond+150*time.Millisecond)
	}
	return 0
}

func (s *sidecar) dialRoute(ctx context.Context, r route) (string, error) {
	if err := s.monitor.dialSlot(ctx); err != nil {
		return "", err
	}
	var generation uint64
	if d := s.monitor; d != nil {
		d.mu.RLock()
		generation = d.generation
		d.mu.RUnlock()
	}
	var dial struct {
		ConnectionID                                 string
		Reused, Prepared, Roaming, LANHint           bool
		LocalRandom, RemoteRandom, EarlyRefresh      bool
		TotalMS, WaitMS, LookupMS, SetupMS, DirectMS int64
		Contacts, Winner                             int
	}
	err := s.call(ctx, "route.dial", map[string]any{"routeId": r.ID, "generation": generation, "remotePublicKey": r.Peer, "keyPair": r.Keys}, &dial)
	if ctx.Err() != nil {
		s.cancelDial(r.ID)
		return "", ctx.Err()
	}
	if err == nil && s.monitor != nil {
		s.monitor.logger.Info("control timing", "route", r.ID, "total_ms", dial.TotalMS, "coordination_ms", dial.WaitMS, "lookup_ms", dial.LookupMS, "negotiation_ms", dial.SetupMS, "direct_ms", dial.DirectMS, "overlap", dial.Prepared, "reused", dial.Reused,
			"roaming_leader", dial.Roaming, "lan_hint", dial.LANHint, "cached_attempts", dial.Contacts, "cached_winner", dial.Winner,
			"local_random", dial.LocalRandom, "remote_random", dial.RemoteRandom, "early_refresh", dial.EarlyRefresh)
	}
	if dial.Reused && s.monitor != nil {
		s.monitor.logger.Info("reused UDP path", "route", r.ID)
	}
	return dial.ConnectionID, err
}

// Cancel a stale attempt, including a connection opened just before its
// reply arrived. Only worker teardown should discard route-scoped hints.
func (s *sidecar) cancelDial(id string) {
	clean, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = s.call(clean, "route.close", map[string]any{"routeId": id, "cancelDialOnly": true}, nil)
}
