// Package musicproxy serves the Music worker from Gluetun's network namespace.
package musicproxy

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"
)

const (
	PasswordFile = "/run/music-proxy-password"
	Refused      = http.StatusMisdirectedRequest
	maxHeader    = 8 << 10
	idle         = 45 * time.Second
	lifetime     = 30 * time.Minute
)

type proxy struct {
	auth      [32]byte
	tunnels   chan struct{}
	resolve   func(context.Context, string, string) ([]netip.Addr, error)
	dial      func(context.Context, string, string) (net.Conn, error)
	local     []netip.Prefix
	tlsConfig *tls.Config
}

// BridgeListen binds the Docker bridge address so a forwarded VPN port can
// never expose the proxy on the tunnel interface.
func BridgeListen() (string, error) {
	iface, err := net.InterfaceByName("eth0")
	if err == nil {
		addresses, err := iface.Addrs()
		if err == nil {
			for _, addr := range addresses {
				prefix, err := netip.ParsePrefix(addr.String())
				if err == nil && prefix.Addr().Is4() && prefix.Addr().IsGlobalUnicast() {
					return net.JoinHostPort(prefix.Addr().String(), "8888"), nil
				}
			}
		}
	}
	return "", errors.New("could not find the Music proxy bridge address")
}

func Server(password []byte) (*http.Server, error) {
	if len(password) != 64 {
		return nil, errors.New("invalid Music proxy credential")
	}
	if _, err := hex.DecodeString(string(password)); err != nil {
		return nil, errors.New("invalid Music proxy credential")
	}
	local, err := net.InterfaceAddrs()
	if err != nil {
		return nil, errors.New("could not read local proxy networks")
	}
	p := newProxy(password)
	for _, addr := range local {
		prefix, err := netip.ParsePrefix(addr.String())
		if err != nil {
			return nil, errors.New("could not read local proxy networks")
		}
		p.local = append(p.local, prefix.Masked())
	}
	return &http.Server{
		Handler: p, ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout: 5 * time.Second, WriteTimeout: 15 * time.Second, MaxHeaderBytes: maxHeader,
		ErrorLog: log.New(io.Discard, "", 0),
	}, nil
}

func newProxy(password []byte) *proxy {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	resolver := &net.Resolver{
		PreferGo: true,
		// Gluetun v3.41.3 settings/dns.go listens here by default.
		// Checked 2026-12-13. Never use Docker's external DNS forwarder.
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, "127.0.0.1:53")
		},
	}
	return &proxy{
		auth:    sha256.Sum256([]byte("music:" + string(password))),
		tunnels: make(chan struct{}, 16), resolve: resolver.LookupNetIP, dial: dialer.DialContext,
	}
}

var hostname = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)

// yt-dlp 2026.10.21, checked 2026-12-13. youtube/_base.py and
// youtube/_video.py use YouTube for the player, googlevideo.com for
// media and ytimg.com for images. youtube/jsc/_builtin/ejs.py downloads
// from GitHub only with remote components enabled. Music disables those.
// archiveorg.py uses HTTPS for metadata, the player and files. The proxy also
// admits Archive.org file server subdomains. bandcamp.py reads tracks
// and artwork from Bandcamp and bcbits.com.
func category(host string) string {
	if len(host) > 253 || !hostname.MatchString(host) {
		return "other"
	}
	// The PO token helper (bgutil-ytdlp-pot-provider 2.0.2 with bgutils-js
	// 4.0.3, checked 2026-12-17) loads YouTube's BotGuard interpreter from
	// the challenge URL, on www.google.com, and asks jnn-pa.googleapis.com
	// for the integrity token (helpers.js buildURL). Only these two hosts.
	if host == "www.google.com" || host == "jnn-pa.googleapis.com" {
		return "youtube"
	}
	for _, site := range []struct{ suffix, name string }{
		{"youtube.com", "youtube"}, {"youtu.be", "youtube"},
		{"googlevideo.com", "youtube"}, {"ytimg.com", "youtube"},
		{"archive.org", "archive"}, {"bandcamp.com", "bandcamp"}, {"bcbits.com", "bandcamp"},
	} {
		if host == site.suffix || strings.HasSuffix(host, "."+site.suffix) {
			return site.name
		}
	}
	return "other"
}

var denied = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}
var publicIPv6 = netip.MustParsePrefix("2000::/3")

func (p *proxy) allowedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" ||
		(ip.Is6() && !publicIPv6.Contains(ip)) {
		return false
	}
	for _, prefixes := range [][]netip.Prefix{denied, p.local} {
		for _, prefix := range prefixes {
			if prefix.Contains(ip) {
				return false
			}
		}
	}
	return true
}

func (p *proxy) authenticate(r *http.Request) bool {
	values := r.Header.Values("Proxy-Authorization")
	if len(values) != 1 {
		return false
	}
	scheme, token, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Basic") {
		return false
	}
	credentials, err := base64.StdEncoding.DecodeString(token)
	if err != nil {
		return false
	}
	hash := sha256.Sum256(credentials)
	return subtle.ConstantTimeCompare(hash[:], p.auth[:]) == 1
}

func (p *proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Each connection carries just one request. A request body is never relayed.
	w.Header().Set("Connection", "close")
	size := len(r.RequestURI) + len(r.Method) + len(r.Host)
	for name, values := range r.Header {
		for _, value := range values {
			size += len(name) + len(value) + 4
		}
	}
	if size > maxHeader {
		w.WriteHeader(http.StatusRequestHeaderFieldsTooLarge)
		return
	}
	if r.ContentLength != 0 || len(r.TransferEncoding) > 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if !p.authenticate(r) {
		slog.Info("music_proxy_auth_refused", "category", "other")
		w.Header().Set("Proxy-Authenticate", `Basic realm="Music"`)
		w.WriteHeader(http.StatusProxyAuthRequired)
		return
	}

	host, site := destination(r)
	if site == "other" {
		p.refuse(w, site)
		return
	}
	select {
	case p.tunnels <- struct{}{}:
		defer func() { <-p.tunnels }()
	default:
		// yt-dlp reads a 503 as a VPN outage, so say it here.
		slog.Info("music_proxy_busy", "category", site)
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	ips, err := p.resolve(ctx, "ip", host+".")
	cancel()
	if err != nil || len(ips) == 0 {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	for _, ip := range ips {
		if !p.allowedIP(ip) {
			p.refuse(w, site)
			return
		}
	}

	if r.Method == http.MethodGet {
		p.get(w, r, host, ips, site)
		return
	}
	upstream, err := p.connect(r.Context(), ips)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer upstream.Close()
	slog.Info("music_proxy_allowed", "category", site)
	tunnel(w, upstream)
}

func (p *proxy) refuse(w http.ResponseWriter, site string) {
	slog.Info("music_proxy_destination_refused", "category", site)
	w.WriteHeader(Refused)
}

func destination(r *http.Request) (string, string) {
	if r.URL.User != nil || r.URL.Opaque != "" || r.URL.Fragment != "" {
		return "", "other"
	}
	switch r.Method {
	case http.MethodConnect:
		host, port, err := net.SplitHostPort(r.RequestURI)
		if err == nil && port == "443" && r.URL.Host == r.RequestURI && r.Host == r.RequestURI {
			host = strings.ToLower(host)
			return host, category(host)
		}
	case http.MethodGet:
		// Bandcamp's extractor can turn a protocol relative media URL into
		// an HTTP URL. Accept that request only for Bandcamp and fetch it
		// over HTTPS on port 443.
		host := strings.ToLower(r.URL.Host)
		if r.URL.Scheme == "http" && r.Host == r.URL.Host && category(host) == "bandcamp" {
			return host, "bandcamp"
		}
	}
	return "", "other"
}

func (p *proxy) connect(ctx context.Context, ips []netip.Addr) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	for _, ip := range ips {
		conn, err := p.dial(ctx, "tcp", net.JoinHostPort(ip.Unmap().String(), "443"))
		if err == nil {
			return conn, nil
		}
	}
	return nil, errors.New("upstream unavailable")
}

func tunnel(w http.ResponseWriter, upstream net.Conn) {
	client, buffer, err := http.NewResponseController(w).Hijack()
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer client.Close()
	end := time.Now().Add(lifetime)
	touch := func() {
		deadline := minTime(end, time.Now().Add(idle))
		client.SetDeadline(deadline)
		upstream.SetDeadline(deadline)
	}
	touch()
	if _, err := buffer.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil || buffer.Flush() != nil {
		return
	}
	done := make(chan struct{}, 1)
	go func() {
		io.Copy(tunnelWriter{upstream, touch}, buffer)
		done <- struct{}{}
		// Close both sides once yt-dlp is done. Waiting for the site to
		// close its keep-alive held the slot for the idle time, so the next
		// song found every slot taken.
		client.Close()
		upstream.Close()
	}()
	io.Copy(tunnelWriter{client, touch}, upstream)
	upstream.Close()
	client.Close()
	<-done
}

type tunnelWriter struct {
	io.Writer
	touch func()
}

func (w tunnelWriter) Write(data []byte) (int, error) {
	w.touch()
	return w.Writer.Write(data)
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
