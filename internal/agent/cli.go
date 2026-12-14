package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const usage = `peerway [--state DIR] COMMAND
  admin invite [--host HOST] [--label LABEL] [--expires 15m] [--qr FILE]
  admin list | admin revoke ID | admin pair < LINK | admin forget ID
  status | diagnostics
  service add --name NAME (--http URL | --tcp HOST:PORT)
  service list
  invite NAME [--route ID] [--label LABEL] [--host HOST] [--expires 24h] [--qr FILE]
  invite list | invite cancel ID
  inspect < LINK
  qr --out FILE < LINK
  join --route ID [--listen 127.0.0.1:PORT] < LINK
  share list | share revoke ID
  url ID | open ID | endpoint ID
  version

State defaults to PEERWAY_STATE or the user configuration directory.
Run peerwayd with the same state directory. Invitations are private.`

func invoke(dir, op string, q request) (string, error) {
	path := filepath.Join(dir, "runtime.json")
	stat, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("no local daemon at %s, start peerwayd with the same state directory", dir)
	}
	if !stat.Mode().IsRegular() || stat.Mode().Perm()&0077 != 0 || stat.Size() > 1024 {
		return "", errors.New("invalid or non-private runtime file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var info runtimeInfo
	if json.Unmarshal(data, &info) != nil || info.Port < 1 || info.Port > 65535 || !validKey(info.Token) {
		return "", errors.New("invalid daemon runtime file")
	}
	body, err := json.Marshal(q)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/v1/%s", info.Port, op), bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+info.Token)
	req.Header.Set("Content-Type", "application/json")
	// Never send local credentials to a proxy or follow a redirect.
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return "", errors.New("cannot reach peerwayd, check the daemon and state directory")
	}
	defer res.Body.Close()
	var reply response
	if decodeJSON(io.LimitReader(res.Body, 4<<20), &reply) != nil {
		return "", errors.New("invalid daemon response")
	}
	if reply.Error != "" {
		return "", errors.New(reply.Error)
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("daemon returned %s", res.Status)
	}
	return reply.Output, nil
}

func CLI(args []string) error {
	global := flag.NewFlagSet("peerway", flag.ContinueOnError)
	state := global.String("state", defaultState(), "daemon state directory")
	show := global.Bool("version", false, "print version")
	global.Usage = func() { fmt.Println(usage) }
	if err := global.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	args = global.Args()
	if *show || len(args) == 1 && args[0] == "version" {
		fmt.Println("peerway", version)
		return nil
	}
	if len(args) == 0 || args[0] == "help" {
		fmt.Println(usage)
		return nil
	}
	cmd, rest := args[0], args[1:]
	var q request
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var op, qr, httpTarget, tcpTarget string
	switch cmd {
	case "status", "diagnostics":
		op = cmd
	case "admin":
		if len(rest) == 0 {
			return errors.New(usage)
		}
		op, rest = "admin/"+rest[0], rest[1:]
		switch op {
		case "admin/invite":
			fs.StringVar(&q.Host, "host", "Peerway", "")
			fs.StringVar(&q.Label, "label", "Controller", "")
			fs.StringVar(&q.Expires, "expires", "15m", "")
			fs.StringVar(&qr, "qr", "", "")
		case "admin/list":
		case "admin/pair":
			raw, err := io.ReadAll(io.LimitReader(os.Stdin, maxInvite+1))
			if err != nil || len(raw) > maxInvite {
				return errInvalid
			}
			q.URI = strings.TrimSpace(string(raw))
			if _, err = readAdmin(q.URI); err != nil {
				return err
			}
		case "admin/revoke", "admin/forget":
			if len(rest) != 1 {
				return errors.New("expected a pairing ID")
			}
			q.ID, rest = rest[0], nil
		default:
			return errors.New(usage)
		}
	case "service", "share":
		if len(rest) == 0 {
			return errors.New(usage)
		}
		op, rest = cmd+"/"+rest[0], rest[1:]
		switch op {
		case "service/list", "share/list":
		case "service/add":
			fs.StringVar(&q.Name, "name", "", "")
			fs.StringVar(&httpTarget, "http", "", "")
			fs.StringVar(&tcpTarget, "tcp", "", "")
		case "share/revoke":
			if len(rest) != 1 {
				return errors.New("usage: peerway share revoke ID")
			}
			q.ID, rest = rest[0], nil
		default:
			return errors.New(usage)
		}
	case "url", "open", "endpoint":
		if len(rest) != 1 {
			return errors.New("expected a share ID")
		}
		q.ID, rest = rest[0], nil
		op = "share/url"
		if cmd == "endpoint" {
			op = "share/endpoint"
		}
	case "invite":
		if len(rest) == 0 {
			return errors.New(usage)
		}
		name := rest[0]
		rest = rest[1:]
		switch name {
		case "list":
			op = "invite/list"
		case "cancel":
			if len(rest) != 1 {
				return errors.New("usage: peerway invite cancel ID")
			}
			op, q.ID, rest = "invite/cancel", rest[0], nil
		default:
			op, q.Name = "invite/create", name
			fs.StringVar(&q.ID, "route", "", "")
			fs.StringVar(&q.Label, "label", "", "")
			fs.StringVar(&q.Host, "host", "Peerway", "")
			fs.StringVar(&q.Expires, "expires", "24h", "")
			fs.StringVar(&qr, "qr", "", "")
		}
	case "join":
		op = "join"
		fs.StringVar(&q.ID, "route", "", "")
		fs.StringVar(&q.Listen, "listen", "", "")
	case "inspect":
	case "qr":
		fs.StringVar(&qr, "out", "", "")
	default:
		return errors.New(usage)
	}
	if err := fs.Parse(rest); err != nil || fs.NArg() != 0 {
		if err == flag.ErrHelp {
			fmt.Println(usage)
			return nil
		}
		return errors.New(usage)
	}
	if op == "service/add" {
		if (httpTarget == "") == (tcpTarget == "") {
			return errors.New("specify exactly one of --http or --tcp")
		}
		q.Target = httpTarget + tcpTarget
		if (httpTarget != "") != (serviceKind(q.Target) == "http") {
			return errors.New("service kind does not match target")
		}
	}
	if cmd == "join" || cmd == "inspect" || cmd == "qr" {
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, maxInvite+1))
		if err != nil || len(raw) > maxInvite {
			return errInvalid
		}
		q.URI = strings.TrimSpace(string(raw))
		inv, err := readInvite(strings.NewReader(q.URI))
		if err != nil {
			return err
		}
		if cmd == "inspect" {
			fmt.Printf("Host %q, service %q, %s, expires %s. Labels are unverified. Direct peers see each other’s IP addresses.\n", inv.Host, inv.Service, strings.ToUpper(inv.Kind), inv.Expires.UTC().Format(time.RFC3339))
			return nil
		}
		if cmd == "qr" {
			return writeQR(qr, q.URI)
		}
	}
	if qr != "" {
		if _, err := os.Lstat(qr); !os.IsNotExist(err) {
			return errors.New("QR output must be a new file")
		}
	}
	result, err := invoke(*state, op, q)
	if err != nil {
		return err
	}
	if result != "" {
		fmt.Println(strings.TrimSuffix(result, "\n"))
	}
	if qr != "" {
		return writeQR(qr, result)
	}
	if cmd == "open" {
		if !strings.HasPrefix(result, "http://p-") || !strings.Contains(result, ".localhost:") {
			return errors.New("invalid local URL")
		}
		tool := "xdg-open"
		if runtime.GOOS == "darwin" {
			tool = "open"
		}
		return exec.Command(tool, result).Run()
	}
	return nil
}
