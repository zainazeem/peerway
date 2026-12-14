package agent

import (
	"context"
	"errors"
	"os"
	"time"
)

const defaultMappingLimit = 384

func validMappingLimit(n int) bool { return n == 256 || n == 384 || n == 512 }

// An explicit operator override takes precedence over the saved UI choice.
func fixedMappingLimit(file *int) (int, error) {
	switch os.Getenv("PEERWAY_NAT_GROWTH") {
	case "":
	case "0", "256":
		return 256, nil
	case "384":
		return 384, nil
	case "1", "512":
		return 512, nil
	default:
		return 0, errors.New("PEERWAY_NAT_GROWTH must be 256, 384 or 512")
	}
	if file == nil {
		return 0, nil
	}
	if !validMappingLimit(*file) {
		return 0, errors.New("network.mapping_limit must be 256, 384 or 512")
	}
	return *file, nil
}

func (d *daemon) mappingLimit() (int, error) {
	if d.cfg.mappingLimit != 0 {
		return d.cfg.mappingLimit, nil
	}
	var limit int
	err := d.db.QueryRow("SELECT coalesce((SELECT mapping_limit FROM host_network WHERE id=1),?)", defaultMappingLimit).Scan(&limit)
	return limit, err
}

func applyMappingLimit(ctx context.Context, s *sidecar, limit int) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var state struct{ MappingLimit int }
	if err := s.call(ctx, "mapping.set", map[string]int{"limit": limit}, &state); err != nil {
		return err
	}
	if state.MappingLimit != limit {
		return errors.New("sidecar did not confirm the socket limit")
	}
	return nil
}

// Publish the new sidecar only after it has the latest saved preference.
func (d *daemon) activateNode(ctx context.Context, s *sidecar) error {
	d.mappingMu.Lock()
	defer d.mappingMu.Unlock()
	limit, err := d.mappingLimit()
	if err != nil {
		return err
	}
	if err = applyMappingLimit(ctx, s, limit); err != nil {
		return err
	}
	d.setNode(s)
	return nil
}

func (d *daemon) setMappingLimit(limit int) error {
	if !validMappingLimit(limit) {
		return errors.New("choose a socket limit of 256, 384 or 512")
	}
	if d.cfg.mappingLimit != 0 {
		return errors.New("the host configuration controls this setting")
	}
	d.mappingMu.Lock()
	defer d.mappingMu.Unlock()
	d.mu.RLock()
	s := d.node
	d.mu.RUnlock()
	if s == nil {
		return errors.New("host is starting, try again shortly")
	}
	if _, err := d.db.Exec("INSERT INTO host_network(id,mapping_limit) VALUES(1,?) ON CONFLICT(id) DO UPDATE SET mapping_limit=excluded.mapping_limit", limit); err != nil {
		return err
	}
	// Finish an accepted update even if the controller disconnects after commit.
	if err := applyMappingLimit(context.Background(), s, limit); err != nil {
		return errors.New("socket limit saved, but the agent could not confirm it. Check diagnostics or restart the agent")
	}
	return nil
}
