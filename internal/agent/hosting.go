package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

type HostedService struct{ Name, Kind, Target string }
type HostGrant struct {
	ID, Name, Label, Target, Phase string
	Expires                        int64
}
type Hosting struct {
	MappingLimit        int
	MappingLocked       bool
	Version, Uptime     string
	Services            []HostedService
	Shares, Invitations []HostGrant
}

// Build a consistent snapshot across redemption, which moves a grant between
// the pending and active lists. No link, seed, digest or peer key is returned.
func (d *daemon) hosting() (string, error) {
	result := Hosting{Version: version, Uptime: time.Since(d.started).Round(time.Second).String(), Services: []HostedService{}, Shares: []HostGrant{}, Invitations: []HostGrant{}}
	limit, err := d.mappingLimit()
	if err != nil {
		return "", err
	}
	result.MappingLimit = limit
	result.MappingLocked = d.cfg.mappingLimit != 0
	rows, err := d.db.Query(`SELECT 'service',name,kind,target,'','',0 FROM services
 UNION ALL SELECT 'pending',service,'',target,id,label,expires FROM invites WHERE status='pending' AND expires>?
 UNION ALL SELECT 'active',coalesce(i.service,r.id),'',r.address,r.id,coalesce(i.label,''),0
 FROM routes r LEFT JOIN invites i ON i.id=r.id AND i.status='used'
 WHERE r.role='host' AND r.revoked_at IS NULL AND r.peer IS NOT NULL
 ORDER BY 2 COLLATE NOCASE,5`, time.Now().UnixMilli())
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var group, kind string
		var g HostGrant
		if err := rows.Scan(&group, &g.Name, &kind, &g.Target, &g.ID, &g.Label, &g.Expires); err != nil {
			return "", err
		}
		switch group {
		case "service":
			result.Services = append(result.Services, HostedService{g.Name, kind, g.Target})
		case "pending":
			d.mu.RLock()
			g.Phase = d.phases["@"+g.ID]
			d.mu.RUnlock()
			result.Invitations = append(result.Invitations, g)
		case "active":
			d.mu.RLock()
			g.Phase = d.phases[g.ID]
			d.mu.RUnlock()
			result.Shares = append(result.Shares, g)
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	b, err := json.Marshal(result)
	return string(b), err
}

func (d *daemon) changeService(q request, update bool) error {
	stmt := "DELETE FROM services"
	var args []any
	if update {
		if !validAddress("host", q.Replacement) || q.Replacement == "echo" {
			return errors.New("invalid replacement target")
		}
		stmt = "UPDATE services SET target=?,kind=?"
		args = []any{q.Replacement, serviceKind(q.Replacement)}
	}
	args = append(args, q.Name, q.Target, time.Now().UnixMilli())
	res, err := d.db.Exec(stmt+` WHERE name=? AND target=?
 AND NOT EXISTS(SELECT 1 FROM invites WHERE service=services.name AND target=services.target AND status='pending' AND expires>?)
 AND NOT EXISTS(SELECT 1 FROM routes r JOIN invites i USING(id) WHERE i.service=services.name AND r.address=services.target AND r.role='host' AND r.revoked_at IS NULL)`, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errors.New("service changed or still shared. Cancel pending invitations and revoke active shares first")
	}
	return nil
}

func testTarget(ctx context.Context, target string) (string, error) {
	if !validAddress("host", target) || target == "echo" {
		return "", errors.New("enter a fixed HTTP(S) origin or TCP host and port")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if serviceKind(target) == "tcp" {
		c, err := (&net.Dialer{}).DialContext(ctx, "tcp", target)
		if err != nil {
			return "", errors.New("TCP connection failed. Check the address and port")
		}
		c.Close()
		return "TCP connection succeeded", nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, target, nil)
	if err != nil {
		return "", err
	}
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "", errors.New("no HTTP response. Check the origin, port and TLS certificate")
	}
	resp.Body.Close()
	return fmt.Sprintf("Reached server · HTTP %d", resp.StatusCode), nil
}

// LocalHost limits the desktop to explicit host operations.
type LocalHost struct {
	State      string
	controller bool
	id         string
}

func (h LocalHost) call(op string, q request) (string, error) {
	if h.controller {
		if !routeName.MatchString(h.id) {
			return "", errors.New("invalid managed host")
		}
		op = "remote/" + h.id + "/" + op
	}
	return invoke(h.State, op, q)
}
func (h LocalHost) Update(name, old, kind, target string) error {
	if err := validateTarget(kind, target); err != nil {
		return err
	}
	_, err := h.call("host/update", request{Name: name, Target: old, Replacement: target})
	return err
}

func (h LocalHost) SetMappingLimit(limit int) error {
	_, err := h.call("host/mapping-limit", request{MappingLimit: limit})
	return err
}
func (h LocalHost) Snapshot() (Hosting, error) {
	var data Hosting
	out, err := h.call("host/list", request{})
	if err == nil {
		err = json.Unmarshal([]byte(out), &data)
	}
	return data, err
}
func validateTarget(kind, target string) error {
	if (kind != "http" && kind != "tcp") || serviceKind(target) != kind || target == "echo" || !validAddress("host", target) {
		return errors.New("use an HTTP(S) origin without a path, or a TCP address like 127.0.0.1:5432")
	}
	return nil
}
func (h LocalHost) Test(kind, target string) (string, error) {
	if err := validateTarget(kind, target); err != nil {
		return "", err
	}
	// Only the local desktop can preview an unsaved target. Remote
	// controllers must supply the saved name via Controller.Test.
	if h.controller {
		return "", errors.New("a local preview cannot test a remote service")
	}
	return testTarget(context.Background(), target)
}
func (h LocalHost) Add(name, kind, target string) error {
	if err := validateTarget(kind, target); err != nil {
		return err
	}
	if !labelOK(name) {
		return errors.New("enter a service name of up to 96 bytes")
	}
	_, err := h.call("service/add", request{Name: name, Target: target})
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint") {
		return errors.New("a service with this name already exists")
	}
	return err
}
func (h LocalHost) Delete(name, target string) error {
	_, err := h.call("host/delete", request{Name: name, Target: target})
	return err
}

type CreatedInvitation struct {
	ID, Link, QR string
	Expires      time.Time
}

func (h LocalHost) Invite(name, target, host, label, expires string) (CreatedInvitation, error) {
	var result CreatedInvitation
	switch expires {
	case "15m", "1h", "24h", "168h":
	default:
		return result, errors.New("choose an invitation lifetime")
	}
	if !labelOK(host) || !labelOK(label) || target == "" {
		return result, errors.New("provide a host name and recipient label of up to 96 bytes each")
	}
	id, err := randomSecret(9)
	if err != nil {
		return result, err
	}
	result.ID = "share-" + id
	link, err := h.call("invite/create", request{ID: result.ID, Name: name, Target: target, Host: host, Label: label, Expires: expires})
	if err != nil {
		return result, err
	}
	p, err := PreviewInvitation(link)
	if err != nil {
		return result, err
	}
	result.Link = link
	result.Expires = p.Expires
	if png, err := qrcode.Encode(link, qrcode.Medium, 768); err == nil {
		result.QR = "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	}
	return result, nil
}
func (h LocalHost) Cancel(id string) error {
	_, err := h.call("invite/cancel", request{ID: id})
	return err
}
func (h LocalHost) Revoke(id string) error {
	_, err := h.call("host/revoke", request{ID: id})
	return err
}
