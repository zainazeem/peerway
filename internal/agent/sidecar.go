package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

type sidecarEvent struct {
	Event  string          `json:"event"`
	Params json.RawMessage `json:"params"`
}

type sidecarResponse struct {
	ID     int             `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Each route gets an event queue, with one shared process and RPC namespace.
type sidecar struct {
	*sidecarProcess
	events chan sidecarEvent
}
type sidecarProcess struct {
	monitor *daemon
	cmd     *exec.Cmd
	stdin   io.WriteCloser

	done    chan struct{}
	exitErr error
	mu      sync.Mutex
	nextID  int
	pending map[int]chan sidecarResponse
}

func bareBinary(script string) string {
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	root := "."
	if filepath.IsAbs(script) {
		root = filepath.Dir(script)
		if filepath.Base(root) == "sidecar" {
			root = filepath.Dir(root)
		}
	}
	return filepath.Join(root, "node_modules", "bare-runtime-"+runtime.GOOS+"-"+arch, "bin", "bare")
}
func startSidecar(ctx context.Context, script string) (*sidecar, error) {
	binary := bareBinary(script)
	if _, err := os.Stat(binary); err != nil {
		return nil, fmt.Errorf("run pnpm install --frozen-lockfile from project root: %w", err)
	}
	cmd := exec.CommandContext(ctx, binary, script)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = os.Stderr
	s := &sidecar{sidecarProcess: &sidecarProcess{cmd: cmd, stdin: stdin, done: make(chan struct{}), pending: make(map[int]chan sidecarResponse)}, events: make(chan sidecarEvent, 256)}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		s.read(stdout)
		_ = cmd.Process.Kill()
		s.exitErr = fmt.Errorf("sidecar stopped: %v", cmd.Wait())
		close(s.done)
	}()
	return s, nil
}

func (s *sidecar) read(r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		var envelope struct {
			ID    int             `json:"id"`
			Event string          `json:"event"`
			Raw   json.RawMessage `json:"-"`
		}
		line := append([]byte(nil), scanner.Bytes()...)
		if err := json.Unmarshal(line, &envelope); err != nil {
			continue
		}
		if envelope.Event != "" {
			var event sidecarEvent
			if json.Unmarshal(line, &event) == nil {
				select {
				case s.events <- event:
				default:
					return
				}
			}
			continue
		}
		var response sidecarResponse
		if json.Unmarshal(line, &response) != nil {
			continue
		}
		s.mu.Lock()
		ch := s.pending[response.ID]
		delete(s.pending, response.ID)
		s.mu.Unlock()
		if ch != nil {
			ch <- response
		}
	}
}

func (s *sidecar) call(ctx context.Context, method string, params, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	s.mu.Lock()
	s.nextID++
	id := s.nextID
	ch := make(chan sidecarResponse, 1)
	s.pending[id] = ch
	request, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err == nil {
		_, err = fmt.Fprintf(s.stdin, "%s\n", request)
	}
	if err != nil {
		delete(s.pending, id)
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	select {
	case response := <-ch:
		if response.Error != nil {
			return errors.New(response.Error.Message)
		}
		if out != nil {
			return json.Unmarshal(response.Result, out)
		}
		return nil
	case <-s.done:
		return s.exitErr
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		return ctx.Err()
	}
}

func (s *sidecar) close() {
	_ = s.cmd.Process.Kill()
	<-s.done
}

type routeKeys struct {
	PublicKey string `json:"publicKey"`
	SecretKey string `json:"secretKey"`
}

type connectionEvent struct {
	ConnectionID    string `json:"connectionId"`
	LocalPublicKey  string `json:"localPublicKey"`
	RemotePublicKey string `json:"remotePublicKey"`
}

type messageEvent struct {
	ConnectionID string         `json:"connectionId"`
	Message      controlMessage `json:"message"`
}
