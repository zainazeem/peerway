package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type ReceivedShare struct {
	SetupMS, RetryMS                      int64
	Retries                               int
	ID, Host, Name, Endpoint, Phase, Path string
	HTTP                                  bool
}
type Library struct {
	Hosts                []ManagedHost
	Shares               []ReceivedShare
	Version              string
	Online, Bootstrapped bool
}

func (d *daemon) library(ctx context.Context) (string, error) {
	hosts, err := d.managedHosts()
	if err != nil {
		return "", err
	}
	lib := Library{Hosts: hosts, Version: version, Shares: []ReceivedShare{}}
	d.mu.RLock()
	s := d.node
	d.mu.RUnlock()
	if s != nil {
		check, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		var status struct{ Online, Bootstrapped bool }
		if s.call(check, "status.get", nil, &status) == nil {
			lib.Online = status.Online
			lib.Bootstrapped = status.Bootstrapped
		}
	}
	rows, err := d.db.Query(`SELECT id,public,address,coalesce(host,''),coalesce(service,''),id IN (SELECT id FROM http_clients)
 FROM routes LEFT JOIN received USING(id) WHERE role='client' AND peer IS NOT NULL AND revoked_at IS NULL ORDER BY 6 DESC,5 COLLATE NOCASE,id`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var item ReceivedShare
		var public string
		if err := rows.Scan(&item.ID, &public, &item.Endpoint, &item.Host, &item.Name, &item.HTTP); err != nil {
			return "", err
		}
		if item.HTTP {
			item.Endpoint = browserOrigin(public, item.Endpoint, item.Name, item.Host) + "/"
		}
		if item.Name == "" {
			item.Name = item.ID
		}
		d.mu.RLock()
		item.Phase = d.phases[item.ID]
		stats := d.timing[item.ID]
		if item.Phase == "reconnecting" {
			item.RetryMS = max(0, time.Until(stats.next).Milliseconds())
		}
		if item.Phase == "connected" || item.Phase == "reconnecting" || item.Phase == "connecting" {
			item.Retries = stats.retries
		}
		if item.Phase == "connected" {
			item.Path = d.paths[item.ID]
			item.SetupMS = stats.setup.Milliseconds()
		}
		d.mu.RUnlock()
		lib.Shares = append(lib.Shares, item)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	b, err := json.Marshal(lib)
	return string(b), err
}

func (d *daemon) clientAction(op, id string) error {
	var ok bool
	if err := d.db.QueryRow("SELECT EXISTS(SELECT 1 FROM routes WHERE id=? AND role='client' AND peer IS NOT NULL AND revoked_at IS NULL)", id).Scan(&ok); err != nil || !ok {
		return errors.New("unknown received share")
	}
	if op == "client/remove" {
		return revokeAndWait(d.db, d.dir, id)
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.warm[id] == nil {
		return errors.New("local listener not ready")
	}
	switch d.phases[id] {
	case "disconnected", "listening":
		select {
		case d.warm[id] <- struct{}{}:
		default:
		}
	}
	return nil
}

// Recipient is the desktop client's narrow, local control API adapter.
type Recipient struct{ State string }
type Preview struct {
	Host, Service, Kind string
	Expires             time.Time
}

func PreviewInvitation(uri string) (Preview, error) {
	inv, err := readInvite(strings.NewReader(uri))
	return Preview{inv.Host, inv.Service, inv.Kind, inv.Expires}, err
}
func (r Recipient) Library() (Library, error) {
	var lib Library
	out, err := invoke(r.State, "client/library", request{})
	if err == nil {
		err = json.Unmarshal([]byte(out), &lib)
	}
	return lib, err
}
func (r Recipient) Join(uri string) error {
	inv, err := readInvite(strings.NewReader(uri))
	if err != nil {
		return err
	}
	q := request{ID: fmt.Sprintf("desktop-%x", sha256.Sum256([]byte(inv.Enrollment)))[:32], URI: uri}
	if inv.Kind == "tcp" {
		q.Listen = "127.0.0.1:0"
	}
	_, err = invoke(r.State, "join", q)
	return err
}
func (r Recipient) Connect(id string) error {
	_, err := invoke(r.State, "client/connect", request{ID: id})
	return err
}
func (r Recipient) Remove(id string) error {
	_, err := invoke(r.State, "client/remove", request{ID: id})
	return err
}
func (r Recipient) URL(id string) (string, error) {
	return invoke(r.State, "share/url", request{ID: id})
}
