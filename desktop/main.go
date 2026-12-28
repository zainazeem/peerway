package main

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	"github.com/wailsapp/wails/v2/pkg/runtime"
	"peerway/internal/agent"
)

//go:embed all:frontend/dist
var assets embed.FS

type Bridge struct {
	recipient agent.Recipient
	mu        sync.Mutex
	ctx       context.Context
	pending   string
	child     *exec.Cmd
	done      chan struct{}
	retry     time.Time
	closing   bool
}

func stateDir() string {
	if dir := os.Getenv("PEERWAY_STATE"); dir != "" {
		return dir
	}
	root, err := os.UserConfigDir()
	if err != nil {
		log.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "Peerway Desktop", "agent-path"))
	if dir := strings.TrimSpace(string(data)); filepath.IsAbs(dir) {
		return dir
	}
	return filepath.Join(root, "peerway")
}

// Attach to an existing daemon when possible. Only terminate a process we started.
func (b *Bridge) startAgent() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closing || b.child != nil || time.Now().Before(b.retry) {
		return nil
	}
	b.retry = time.Now().Add(10 * time.Second)
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(filepath.Dir(exe), "../Resources/runtime/bin/peerwayd"), "--state", b.recipient.State, "--exit-on-stdin-close")
	// Exec keeps the write end until Wait. A force quit also closes it,
	// so the bundled daemon can drain its sessions without a shutdown hook.
	if _, err := cmd.StdinPipe(); err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	b.child = cmd
	b.done = make(chan struct{})
	go func() {
		cmd.Wait()
		b.mu.Lock()
		defer b.mu.Unlock()
		b.child = nil
		close(b.done)
	}()
	return nil
}
func (b *Bridge) shutdown(context.Context) {
	b.mu.Lock()
	b.closing = true
	child, done := b.child, b.done
	b.mu.Unlock()
	if child != nil {
		child.Process.Signal(os.Interrupt)
		select {
		case <-done:
		case <-time.After(4 * time.Second):
			child.Process.Kill()
		}
	}
}
func (b *Bridge) Library() (agent.Library, error) {
	lib, err := b.recipient.Library()
	if err != nil {
		if err.Error() == "unknown operation" {
			return lib, errors.New("Update peerwayd to use the desktop client.")
		}
		if b.startAgent() != nil {
			return lib, errors.New("Could not start the bundled agent. Reinstall Peerway.")
		}
		return lib, errors.New("Waiting for the local agent. Retrying automatically…")
	}
	return lib, nil
}
func (b *Bridge) Preview(uri string) (agent.Preview, error) { return agent.PreviewInvitation(uri) }
func (b *Bridge) Join(uri string) error                     { return b.recipient.Join(uri) }
func (b *Bridge) Remove(id string) error                    { return b.recipient.Remove(id) }
func (b *Bridge) Connect(id string) error                   { return b.recipient.Connect(id) }

func (b *Bridge) Open(id string) error {
	url, err := b.recipient.URL(id)
	if err != nil {
		return err
	}
	if !agent.IsShareURL(url) {
		return errors.New("unexpected web address")
	}
	return exec.Command("/usr/bin/open", url).Run()
}
func (b *Bridge) TakeInvitation() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	uri := b.pending
	b.pending = ""
	return uri
}
func (b *Bridge) show(uri string) {
	b.mu.Lock()
	if uri != "" {
		b.pending = uri
	}
	ctx := b.ctx
	b.mu.Unlock()
	if ctx != nil {
		runtime.Show(ctx)
		runtime.WindowShow(ctx)
	}
}
func (b *Bridge) onURL(url string) {
	if (strings.HasPrefix(url, "peerway://join#") || strings.HasPrefix(url, "peerway://admin#")) && len(url) <= 4096 {
		b.show(url)
	}
}
func main() {
	root, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		log.Fatal(err)
	}
	b := &Bridge{recipient: agent.Recipient{State: stateDir()}}
	err = wails.Run(&options.App{
		Title: "Peerway", Width: 950, Height: 610, MinWidth: 790, MinHeight: 480,
		HideWindowOnClose: true, StartHidden: slices.Contains(os.Args, "--hidden"),
		AssetServer: &assetserver.Options{Assets: root},
		OnDomReady: func(ctx context.Context) {
			b.mu.Lock()
			b.ctx = ctx
			pending := b.pending != ""
			b.mu.Unlock()
			installMenu(b, ctx)
			if pending {
				b.show("")
			}
		},
		OnShutdown: b.shutdown,
		Bind:       []interface{}{b, &agent.LocalHost{State: b.recipient.State}, &agent.Controller{State: b.recipient.State}},
		Mac:        &mac.Options{TitleBar: mac.TitleBarHiddenInset(), OnUrlOpen: b.onURL, DisableEscapeExitsFullscreen: true},
	})
	if err != nil {
		log.Fatal(err)
	}
}
