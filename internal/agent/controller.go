package agent

import (
	"errors"
	"time"
)

// Only the desktop's explicit commands are bound into the webview.
type Controller struct{ State string }
type AdminPreview struct {
	Host    string
	Expires time.Time
}

func (c Controller) Preview(uri string) (AdminPreview, error) {
	inv, err := readAdmin(uri)
	if err != nil {
		return AdminPreview{}, errors.New("invalid or expired administrator invitation")
	}
	return AdminPreview{inv.Host, inv.Expires}, nil
}
func (c Controller) Pair(uri string) (string, error) {
	if _, err := readAdmin(uri); err != nil {
		return "", err
	}
	return invoke(c.State, "admin/pair", request{URI: uri})
}
func (c Controller) Forget(id string) error {
	_, err := invoke(c.State, "admin/forget", request{ID: id})
	return err
}
func (c Controller) remote(id string) LocalHost {
	return LocalHost{State: c.State, controller: true, id: id}
}
func (c Controller) SetMappingLimit(id string, limit int) error {
	return c.remote(id).SetMappingLimit(limit)
}
func (c Controller) Snapshot(id string) (Hosting, error) { return c.remote(id).Snapshot() }
func (c Controller) Add(id, name, kind, target string) error {
	return c.remote(id).Add(name, kind, target)
}
func (c Controller) Delete(id, name, target string) error { return c.remote(id).Delete(name, target) }
func (c Controller) Update(id, name, old, kind, target string) error {
	return c.remote(id).Update(name, old, kind, target)
}
func (c Controller) Test(id, name, kind, target string) (string, error) {
	if err := validateTarget(kind, target); err != nil {
		return "", err
	}
	return c.remote(id).call("host/test", request{Name: name, Target: target})
}
func (c Controller) Invite(id, name, target, host, label, expires string) (CreatedInvitation, error) {
	return c.remote(id).Invite(name, target, host, label, expires)
}
func (c Controller) Cancel(id, grant string) error { return c.remote(id).Cancel(grant) }
func (c Controller) Revoke(id, grant string) error { return c.remote(id).Revoke(grant) }
