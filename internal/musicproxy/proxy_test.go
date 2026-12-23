package musicproxy

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

const testPassword = "test credential"

func authorized() string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte("music:"+testPassword))
}

func fixtureProxy() *proxy {
	p := newProxy([]byte(testPassword))
	p.resolve = func(_ context.Context, _, _ string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
	}
	p.dial = func(_ context.Context, _, _ string) (net.Conn, error) {
		return nil, errors.New("fixture connection unavailable")
	}
	return p
}

func TestProxyPolicy(t *testing.T) {
	p := fixtureProxy()
	for _, tc := range []struct {
		method, target, auth string
		want                 int
	}{
		{http.MethodConnect, "www.youtube.com:443", "", 407},
		{http.MethodConnect, "www.youtube.com:443", "Basic d3Jvbmc=", 407},
		{http.MethodConnect, "www.youtube.com:443", authorized(), 502},
		{http.MethodConnect, "WWW.YouTube.COM:443", authorized(), 502},
		{http.MethodConnect, "www.youtube.com.:443", authorized(), Refused},
		{http.MethodConnect, "https://www.youtube.com:443", authorized(), Refused},
		{http.MethodConnect, "manifest.googlevideo.com:443", authorized(), 502},
		{http.MethodConnect, "i.ytimg.com:443", authorized(), 502},
		{http.MethodConnect, "ia800001.us.archive.org:443", authorized(), 502},
		{http.MethodConnect, "artist.bandcamp.com:443", authorized(), 502},
		{http.MethodConnect, "t4.bcbits.com:443", authorized(), 502},
		{http.MethodConnect, "www.google.com:443", authorized(), 502},
		{http.MethodConnect, "jnn-pa.googleapis.com:443", authorized(), 502},
		{http.MethodConnect, "accounts.google.com:443", authorized(), Refused},
		{http.MethodConnect, "storage.googleapis.com:443", authorized(), Refused},
		{http.MethodConnect, "archive.org.evil.test:443", authorized(), Refused},
		{http.MethodConnect, "evil-archive.org:443", authorized(), Refused},
		{http.MethodConnect, "example.net:443", authorized(), Refused},
		{http.MethodConnect, "1.1.1.1:443", authorized(), Refused},
		{http.MethodConnect, "127.0.0.1:8080", authorized(), Refused},
		{http.MethodConnect, "127.0.0.1:443", authorized(), Refused},
		{http.MethodConnect, "[::1]:443", authorized(), Refused},
		{http.MethodConnect, "music.youtube.com:80", authorized(), Refused},
		{http.MethodConnect, "archive.org:444", authorized(), Refused},
		{http.MethodGet, "http://t4.bcbits.com/file", authorized(), 502},
		{http.MethodGet, "http://t4.bcbits.com:80/file", authorized(), Refused},
		{http.MethodGet, "http://archive.org/file", authorized(), Refused},
		{http.MethodPost, "http://t4.bcbits.com/file", authorized(), Refused},
	} {
		t.Run(tc.method+" "+tc.target, func(t *testing.T) {
			request := httptest.NewRequest(tc.method, tc.target, nil)
			if tc.auth != "" {
				request.Header.Set("Proxy-Authorization", tc.auth)
			}
			response := httptest.NewRecorder()
			p.ServeHTTP(response, request)
			if response.Code != tc.want {
				t.Fatalf("status %d, want %d", response.Code, tc.want)
			}
		})
	}
}

func TestProxyRefusesUnsafeDNSResults(t *testing.T) {
	p := fixtureProxy()
	p.local = []netip.Prefix{netip.MustParsePrefix("9.0.0.0/24")}
	p.dial = func(_ context.Context, _, _ string) (net.Conn, error) {
		t.Error("attempted to dial an unsafe DNS result")
		return nil, errors.New("unexpected dial")
	}
	for _, addr := range []string{
		"127.0.0.1", "::1", "10.1.2.3", "172.16.0.2", "192.168.0.2",
		"169.254.0.2", "100.64.0.2", "0.0.0.0", "224.1.2.3", "ff01::1",
		"2001:0:1234::1", "2002:c0a8:101::1", "::", "fe80::a", "fc00::a", "::ffff:127.0.0.1", "64:ff9b::a00:1", "9.0.0.5",
	} {
		t.Run(addr, func(t *testing.T) {
			p.resolve = func(_ context.Context, _, _ string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr(addr)}, nil
			}
			request := httptest.NewRequest(http.MethodConnect, "www.youtube.com:443", nil)
			request.Header.Set("Proxy-Authorization", authorized())
			w := httptest.NewRecorder()
			p.ServeHTTP(w, request)
			if w.Code != Refused {
				t.Fatalf("unsafe address produced status %d", w.Code)
			}
		})
	}
}

func TestProxyTunnelsOnlyToCheckedIP(t *testing.T) {
	p := fixtureProxy()
	p.resolve = func(_ context.Context, network, name string) ([]netip.Addr, error) {
		if network != "ip" || name != "www.youtube.com." {
			t.Error("unexpected DNS request")
		}
		return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
	}
	p.dial = func(_ context.Context, network, target string) (net.Conn, error) {
		if network != "tcp" || target != "1.1.1.1:443" {
			t.Error("did not dial the checked IP")
		}
		proxy, upstream := net.Pipe()
		go func() {
			defer upstream.Close()
			data := make([]byte, 4)
			if _, err := io.ReadFull(upstream, data); err == nil && string(data) == "ping" {
				upstream.Write([]byte("pong"))
			}
		}()
		return proxy, nil
	}
	server := httptest.NewServer(p)
	defer server.Close()
	conn, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprintf(conn, "CONNECT www.youtube.com:443 HTTP/1.1\r\nHost: www.youtube.com:443\r\nProxy-Authorization: %s\r\n\r\nping", authorized())
	buf := bufio.NewReader(conn)
	response, err := http.ReadResponse(buf, &http.Request{Method: http.MethodConnect})
	if err != nil || response.StatusCode != 200 {
		t.Fatal("CONNECT was refused", err)
	}
	body := make([]byte, 4)
	if _, err := io.ReadFull(buf, body); err != nil || string(body) != "pong" {
		t.Fatal("tunnel did not relay bytes", err)
	}
}

func TestProxyRequestLimits(t *testing.T) {
	s, err := Server([]byte(strings.Repeat("a", 64)))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(s.Handler)
	server.Config = s
	server.Start()
	defer server.Close()
	for _, tc := range []struct {
		headers, body string
		want          int
	}{
		{"X-Large: " + strings.Repeat("b", 32<<10) + "\r\n", "", 431},
		{"X-Large: " + strings.Repeat("b", maxHeader) + "\r\n", "", 431},
		{"Content-Length: 1\r\n", "x", 400},
		{"Transfer-Encoding: chunked\r\n", "1\r\nx\r\n0\r\n\r\n", 400},
	} {
		conn, err := net.Dial("tcp", server.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(3 * time.Second))
		fmt.Fprintf(conn, "CONNECT www.youtube.com:443 HTTP/1.1\r\nHost: www.youtube.com:443\r\n%s\r\n%s", tc.headers, tc.body)
		response, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
		conn.Close()
		if err != nil || response.StatusCode != tc.want {
			t.Fatalf("request limit did not give %d: %v, %v", tc.want, response, err)
		}
	}
}

func TestProxyCapsConcurrentTunnels(t *testing.T) {
	p := fixtureProxy()
	for range cap(p.tunnels) {
		p.tunnels <- struct{}{}
	}
	p.resolve = func(context.Context, string, string) ([]netip.Addr, error) {
		t.Error("overloaded proxy attempted to look up a destination")
		return nil, errors.New("unexpected lookup")
	}
	request := httptest.NewRequest(http.MethodConnect, "youtube.com:443", nil)
	request.Header.Set("Proxy-Authorization", authorized())
	response := httptest.NewRecorder()
	p.ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("overloaded proxy responded %d", response.Code)
	}
}

// A tunnel ends when yt-dlp closes its side, even when the site keeps its
// side open, so the slot is free for the next song.
func TestProxyFreesATunnelWhenTheClientCloses(t *testing.T) {
	p := fixtureProxy()
	p.dial = func(context.Context, string, string) (net.Conn, error) {
		proxy, upstream := net.Pipe()
		t.Cleanup(func() { upstream.Close() })
		go io.Copy(io.Discard, upstream) // the site never answers or closes
		return proxy, nil
	}
	server := httptest.NewServer(p)
	defer server.Close()
	conn, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprintf(conn, "CONNECT www.youtube.com:443 HTTP/1.1\r\nHost: www.youtube.com:443\r\nProxy-Authorization: %s\r\n\r\n", authorized())
	if response, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect}); err != nil || response.StatusCode != 200 {
		t.Fatal("CONNECT was refused", err)
	}
	if len(p.tunnels) != 1 {
		t.Fatalf("%d tunnels in use", len(p.tunnels))
	}
	conn.Close()
	deadline := time.Now().Add(2 * time.Second)
	for len(p.tunnels) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the slot stayed taken after the client closed")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
