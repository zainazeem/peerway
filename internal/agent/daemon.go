package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pelletier/go-toml/v2"
)

var version = "dev"

type nodeConfig struct {
	mappingLimit      int
	script, bootstrap string
	stun              []string
	local             bool
	idle              time.Duration
}

type fileConfig struct {
	Network struct {
		MappingLimit *int     `toml:"mapping_limit"`
		STUN         []string `toml:"stun"`
	} `toml:"network"`
	DHT struct {
		Bootstrap any `toml:"bootstrap"`
	} `toml:"dht"`
	Session struct {
		Idle string `toml:"idle"`
	} `toml:"session"`
}

func installRoot() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Dir(filepath.Dir(exe))
}

func defaultState() string {
	if dir := os.Getenv("PEERWAY_STATE"); dir != "" {
		return dir
	}
	// Preserve existing pairings in a development checkout.
	root := installRoot()
	if _, err := os.Stat(filepath.Join(root, defaultSidecar)); err == nil {
		return filepath.Join(root, ".peerway", "phase1")
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "peerway")
}

func loadConfig(path string, required bool) (nodeConfig, error) {
	cfg := nodeConfig{idle: 5 * time.Minute, stun: splitList(defaultSTUN)}
	f, err := os.Open(path)
	if !required && os.IsNotExist(err) {
		cfg.mappingLimit, err = fixedMappingLimit(nil)
		return cfg, err
	}
	if err != nil {
		return cfg, err
	}
	defer f.Close()
	return decodeConfig(f, path, cfg)
}

func decodeConfig(f io.Reader, path string, cfg nodeConfig) (nodeConfig, error) {
	var err error
	var raw fileConfig
	if err := toml.NewDecoder(f).DisallowUnknownFields().Decode(&raw); err != nil {
		return cfg, fmt.Errorf("invalid configuration in %s: %w", path, err)
	}
	cfg.mappingLimit, err = fixedMappingLimit(raw.Network.MappingLimit)
	if err != nil {
		return cfg, err
	}
	if raw.Session.Idle != "" {
		cfg.idle, err = time.ParseDuration(raw.Session.Idle)
		if err != nil || cfg.idle <= 0 {
			return cfg, errors.New("session.idle must be a positive duration")
		}
	}
	if raw.Network.STUN != nil {
		if len(raw.Network.STUN) == 0 {
			return cfg, errors.New("network.stun must contain servers")
		}
		cfg.stun = raw.Network.STUN
	}
	switch b := raw.DHT.Bootstrap.(type) {
	case nil:
	case string:
		if b != "default" {
			return cfg, errors.New("use default or an array for dht.bootstrap")
		}
	case []any:
		if len(b) == 0 {
			return cfg, errors.New("empty dht.bootstrap")
		}
		var nodes []string
		for _, v := range b {
			n, ok := v.(string)
			if !ok || strings.Contains(n, ",") || n == "" {
				return cfg, errors.New("invalid bootstrap node")
			}
			nodes = append(nodes, n)
		}
		cfg.bootstrap = strings.Join(nodes, ",")
	default:
		return cfg, errors.New("invalid dht.bootstrap")
	}
	return cfg, nil
}

func (cfg nodeConfig) validate() error {
	if cfg.idle <= 0 {
		return errors.New("idle must be positive")
	}
	for _, addr := range append(splitList(cfg.bootstrap), cfg.stun...) {
		host, port, err := net.SplitHostPort(addr)
		n, e := strconv.ParseUint(port, 10, 16)
		if err != nil || host == "" || e != nil || n == 0 {
			return errors.New("network addresses must be host:port")
		}
	}
	return nil
}

type dialStats struct {
	setup   time.Duration
	retries int
	next    time.Time
}

type daemon struct {
	generation  uint64
	timing      map[string]dialStats
	network     context.Context
	endNetwork  context.CancelFunc
	nextDial    time.Time
	adminMu     sync.Mutex
	mappingMu   sync.Mutex
	controllers map[string]chan adminCall
	serviceMu   sync.Mutex
	logger      *slog.Logger
	db          *sql.DB
	dir         string
	cfg         nodeConfig
	started     time.Time
	mu          sync.RWMutex
	node        *sidecar
	paths       map[string]string
	warm        map[string]chan struct{}
	phases      map[string]string
	enrolling   chan struct{}
}

func (d *daemon) setNode(s *sidecar) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.node = s
	d.rotateNetwork()
	d.controllers = make(map[string]chan adminCall)
	d.timing = make(map[string]dialStats)
	d.paths = make(map[string]string)
	d.warm = make(map[string]chan struct{})
	d.phases = make(map[string]string)
}

func (s *sidecar) mark(id, phase string) {
	d := s.monitor
	if d == nil {
		return
	}
	if phase == "" {
		d.logger.Info("route closed", "route", id)
	} else {
		d.logger.Info("route state", "route", id, "state", phase)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if phase == "" {
		delete(d.phases, id)
		delete(d.timing, id)
	} else {
		d.phases[id] = phase
	}
}

type runtimeInfo struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
}

func publishRuntime(dir string, info runtimeInfo) error {
	f, err := os.CreateTemp(dir, ".runtime-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(info); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, "runtime.json"))
}

// Daemon owns the state lock and local API for its lifetime, including DHT restarts.
func Daemon(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("peerwayd", flag.ContinueOnError)
	state := fs.String("state", defaultState(), "private directory for SQLite, config.toml and runtime.json")
	config := fs.String("config", "", "configuration path (defaults to STATE/config.toml)")
	local := fs.Bool("local", false, "isolated loopback tests only")
	bootstrap := fs.String("dht-bootstrap", "", "comma-separated DHT bootstrap servers")
	idle := fs.Duration("idle", 0, "session idle interval")
	watch := fs.Bool("exit-on-stdin-close", false, "exit when the supervising desktop closes its pipe")
	show := fs.Bool("version", false, "print version")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if *show {
		fmt.Println("peerwayd", version, runtime.GOOS, runtime.GOARCH)
		return nil
	}
	if fs.NArg() != 0 || *state == "" {
		return errors.New("expected peerwayd [--state DIR] [--config FILE]")
	}
	dir, err := filepath.Abs(*state)
	if err != nil {
		return err
	}
	path := *config
	if path == "" {
		path = filepath.Join(dir, "config.toml")
	}
	cfg, err := loadConfig(path, *config != "")
	if err != nil {
		return err
	}
	cfg.local = *local
	if *bootstrap != "" {
		cfg.bootstrap = *bootstrap
	}
	if *idle != 0 {
		cfg.idle = *idle
	}
	if err = cfg.validate(); err != nil {
		return err
	}
	cfg.script = filepath.Join(installRoot(), "lib", "peerway", "hyperdht-sidecar.mjs")
	if _, err = os.Stat(cfg.script); os.IsNotExist(err) {
		cfg.script = filepath.Join(installRoot(), defaultSidecar)
	}
	if _, err = os.Stat(cfg.script); err != nil {
		return fmt.Errorf("missing sidecar: %w", err)
	}
	if info, err := os.Stat(bareBinary(cfg.script)); err != nil || info.Mode().Perm()&0111 == 0 {
		return errors.New("missing native Bare runtime, install the complete Peerway package")
	}
	db, err := openStore(dir)
	if err != nil {
		return err
	}
	defer db.Close()
	lock, err := takeLock(dir, "agent")
	if err != nil {
		return fmt.Errorf("cannot acquire agent lock: %w", err)
	}
	defer lock.Close()
	d := &daemon{logger: slog.New(slog.NewJSONHandler(os.Stderr, nil)), db: db, dir: dir, cfg: cfg, started: time.Now(), enrolling: make(chan struct{}, 1)}
	if *watch {
		child, cancel := context.WithCancel(ctx)
		defer cancel()
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			cancel()
		}()
		ctx = child
	}
	return d.serve(ctx)
}

func (d *daemon) serve(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	token, err := randomSecret(32)
	if err != nil {
		return err
	}
	info := runtimeInfo{listener.Addr().(*net.TCPAddr).Port, token}
	if err = publishRuntime(d.dir, info); err != nil {
		return err
	}
	defer os.Remove(filepath.Join(d.dir, "runtime.json"))
	srv := &http.Server{Handler: d.handler(info), ReadTimeout: 8 * time.Second, WriteTimeout: 65 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8192, DisableGeneralOptionsHandler: true,
		BaseContext: func(net.Listener) context.Context { return ctx }}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(listener); cancel() }()
	d.logger.Info("local control ready", "version", version)
	if !d.cfg.local {
		go d.watchNetwork(ctx)
	}
	runErr := supervise(ctx, d.db, d.dir, d.cfg, d)
	cancel()
	stop, end := context.WithTimeout(context.Background(), 5*time.Second)
	defer end()
	if err = srv.Shutdown(stop); err != nil {
		srv.Close()
	}
	if e := <-done; e != nil && !errors.Is(e, http.ErrServerClosed) {
		return e
	}
	return runErr
}

func decodeJSON(r io.Reader, v any) error {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("unexpected trailing data")
	}
	return nil
}
