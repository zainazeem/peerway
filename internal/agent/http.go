package agent

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Neither the upstream address nor the browser's local port is a dialing
// instruction on the wire. Both proxies speak HTTP/1.1 to a fixed origin.
const wireOrigin = "http://peerway.internal"

func httpOrigin(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") || (u.Path != "" && u.Path != "/") || u.RawPath != "" || strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("expected an HTTP or HTTPS origin without credentials, path, query or fragment")
	}
	if port := u.Port(); port != "" && !validAddress("host", net.JoinHostPort(u.Hostname(), port)) {
		return nil, errors.New("invalid target port")
	}
	u.Path = ""
	return u, nil
}

// Keep each pairing in one DNS label. The 96-bit suffix isolates even
// identically named shares. The saved invitation labels never track renames.
var nonSlug = regexp.MustCompile("[^a-z0-9]+")

func slug(label, fallback string) string {
	s := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(label), "-"), "-")
	if s == "" {
		return fallback
	}
	return s
}

func browserOrigin(public, address, service, host string) string {
	if service == "" || host == "" {
		return legacyOrigin(public, address)
	}
	s, h := slug(service, "service"), slug(host, "host")
	// 63 bytes minus "-on-", "-" and 24 hex digits. Share unused space.
	const budget = 34
	s = strings.TrimRight(s[:min(len(s), max(budget/2, budget-len(h)))], "-")
	h = strings.TrimRight(h[:min(len(h), budget-len(s))], "-")
	return shareOrigin(public, address, s+"-on-"+h)
}

var localShareURL = regexp.MustCompile(`^http://(p|[a-z0-9][a-z0-9-]*-on-[a-z0-9][a-z0-9-]*)-[a-f0-9]{24}\.localhost:([1-9][0-9]{0,4})/$`)

// IsShareURL constrains browser launches by the desktop and CLI, including
// replies from older agents that use only the pairing hash.
func IsShareURL(raw string) bool {
	m := localShareURL.FindStringSubmatch(raw)
	return m != nil && len(m[1]) <= 38 && !strings.Contains(m[1], "--") && validAddress("client", "127.0.0.1:"+m[2])
}

func legacyOrigin(public, address string) string {
	return shareOrigin(public, address, "p")
}

func shareOrigin(public, address, prefix string) string {
	sum := sha256.Sum256([]byte("peerway/http/" + public))
	_, port, _ := net.SplitHostPort(address)
	return fmt.Sprintf("http://%s-%x.localhost:%s", prefix, sum[:12], port)
}

func sameOrigin(u, origin *url.URL) bool {
	return u.User == nil && strings.EqualFold(u.Host, origin.Host) && (u.Scheme == "" || u.Scheme == origin.Scheme)
}

// Only replace exact upstream origins. Relative redirects stay relative.
func adaptResponse(res *http.Response, upstream, local *url.URL) {
	if v := res.Header.Get("Location"); v != "" {
		if u, err := url.Parse(v); err == nil && sameOrigin(u, upstream) {
			u.Host = local.Host
			u.Scheme = local.Scheme
			res.Header.Set("Location", u.String())
		}
	}
	// Preserve cookie attributes verbatim. Never broaden a cookie to a parent
	// domain or allow the application to set cookies for another local share.
	cookies := res.Header.Values("Set-Cookie")
	res.Header.Del("Set-Cookie")
	for _, value := range cookies {
		parts := strings.Split(value, ";")
		kept := parts[:1]
		ok := true
		for _, part := range parts[1:] {
			k, v, _ := strings.Cut(part, "=")
			if !strings.EqualFold(strings.TrimSpace(k), "Domain") {
				kept = append(kept, part)
				continue
			}
			if !strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(v), "."), upstream.Hostname()) {
				ok = false
			}
		}
		if ok {
			res.Header.Add("Set-Cookie", strings.Join(kept, ";"))
		}
	}
	res.Header.Del("Alt-Svc")
}

type dialFunc func(context.Context, string, string) (net.Conn, error)

func proxy(local, upstream *url.URL, dial dialFunc) (http.Handler, func()) {
	transport := &http.Transport{
		DialContext: dial, DisableCompression: true, MaxIdleConnsPerHost: 16,
		IdleConnTimeout: 15 * time.Second, TLSHandshakeTimeout: 10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	rp := &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1,
		ErrorLog:      log.New(io.Discard, "", 0),
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, "Peerway service unavailable", http.StatusBadGateway)
		},
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(upstream)
			p.Out.Host = upstream.Host
			for name := range p.Out.Header {
				if strings.HasPrefix(strings.ToLower(name), "x-forwarded-") {
					p.Out.Header.Del(name)
				}
			}
			p.Out.Header.Del("X-Real-IP")
			if p.In.Header.Get("Origin") != "" {
				p.Out.Header.Set("Origin", upstream.String())
			}
			if v := p.In.Referer(); v != "" {
				p.Out.Header.Del("Referer")
				if u, err := url.Parse(v); err == nil && sameOrigin(u, local) {
					u.Scheme, u.Host = upstream.Scheme, upstream.Host
					p.Out.Header.Set("Referer", u.String())
				}
			}
		},
		ModifyResponse: func(res *http.Response) error { adaptResponse(res, upstream, local); return nil },
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Host, local.Host) || r.URL.IsAbs() || r.Method == http.MethodConnect || !strings.HasPrefix(r.RequestURI, "/") {
			http.Error(w, "Unknown Peerway origin", http.StatusMisdirectedRequest)
			return
		}
		if origins := r.Header.Values("Origin"); len(origins) > 1 || len(origins) == 1 && !strings.EqualFold(origins[0], local.String()) {
			http.Error(w, "Unexpected origin", http.StatusForbidden)
			return
		}
		if upgrade := r.Header.Get("Upgrade"); upgrade != "" && !strings.EqualFold(upgrade, "websocket") {
			http.Error(w, "Unsupported upgrade", http.StatusBadRequest)
			return
		}
		// A streaming upstream can send headers and response chunks while it
		// is still reading the upload. Do not drain the request ahead of it.
		if r.Body != http.NoBody && r.ProtoMajor == 1 {
			if err := http.NewResponseController(w).EnableFullDuplex(); err != nil {
				http.Error(w, "Streaming unavailable", http.StatusInternalServerError)
				return
			}
		}
		rp.ServeHTTP(w, r)
	})
	return handler, transport.CloseIdleConnections
}

func proxyServer(h http.Handler) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, DisableGeneralOptionsHandler: true, ErrorLog: log.New(io.Discard, "", 0)}
}

// Accept decrypted Hysteria streams entirely in process, without opening a
// second TCP port on the host.
type pipeListener struct {
	incoming chan net.Conn
	done     chan struct{}
	once     sync.Once
}

func (l *pipeListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case <-l.done:
		return nil, net.ErrClosed
	case c := <-l.incoming:
		return c, nil
	}
}
func (l *pipeListener) Close() error { l.once.Do(func() { close(l.done) }); return nil }
func (l *pipeListener) dial() (net.Conn, error) {
	a, b := net.Pipe()
	select {
	case l.incoming <- b:
		return a, nil
	case <-l.done:
		a.Close()
		b.Close()
		return nil, net.ErrClosed
	}
}

func hostHTTP(target string) (*pipeListener, func(), error) {
	upstream, err := httpOrigin(target)
	if err != nil {
		return nil, nil, err
	}
	wire, _ := url.Parse(wireOrigin)
	dialer := net.Dialer{Timeout: 8 * time.Second}
	handler, release := proxy(wire, upstream, dialer.DialContext)
	l := &pipeListener{incoming: make(chan net.Conn), done: make(chan struct{})}
	srv := proxyServer(handler)
	go srv.Serve(l)
	return l, func() { l.Close(); srv.Close(); release() }, nil
}

func browserGateway(ctx context.Context, r route, ipv4 net.Listener, incoming chan<- net.Conn) (func(), error) {
	origin, _ := url.Parse(browserOrigin(r.Keys.PublicKey, r.Address, r.Service, r.Host))
	wire, _ := url.Parse(wireOrigin)
	ipv6, err := net.Listen("tcp6", net.JoinHostPort("::1", origin.Port()))
	if err != nil {
		return nil, err
	}
	dial := func(call context.Context, _, _ string) (net.Conn, error) {
		a, b := net.Pipe()
		select {
		case incoming <- b:
			return a, nil
		case <-call.Done():
		case <-ctx.Done():
		}
		a.Close()
		b.Close()
		return nil, net.ErrClosed
	}
	handler, release := proxy(origin, wire, dial)
	// Serve old bookmarks on their original origin, preserving cookies and
	// redirects. Each proxy still checks its own Host and Origin exactly.
	legacy, _ := url.Parse(legacyOrigin(r.Keys.PublicKey, r.Address))
	if legacy.Host != origin.Host {
		old, closeOld := proxy(legacy, wire, dial)
		current, closeCurrent := handler, release
		handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if strings.EqualFold(req.Host, legacy.Host) {
				old.ServeHTTP(w, req)
				return
			}
			current.ServeHTTP(w, req)
		})
		release = func() { closeCurrent(); closeOld() }
	}
	srv := proxyServer(handler)
	go srv.Serve(ipv4)
	go srv.Serve(ipv6)
	fmt.Println("HTTP ready", r.ID)
	return func() { srv.Close(); release() }, nil
}
