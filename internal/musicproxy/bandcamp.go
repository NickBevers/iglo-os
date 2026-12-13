package musicproxy

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"time"
)

func (p *proxy) get(w http.ResponseWriter, r *http.Request, host string, ips []netip.Addr, site string) {
	ctx, cancel := context.WithTimeout(r.Context(), lifetime)
	defer cancel()
	end, _ := ctx.Deadline()
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			conn, err := p.connect(ctx, ips)
			if err != nil {
				return nil, err
			}
			return idleReadConn{Conn: conn, end: end}, nil
		},
		TLSClientConfig: p.tlsConfig, DisableKeepAlives: true, DisableCompression: true, TLSHandshakeTimeout: 8 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second, MaxResponseHeaderBytes: 64 << 10,
	}
	request := r.Clone(ctx)
	request.RequestURI = ""
	request.URL.Scheme, request.URL.Host, request.Host = "https", host, host
	request.Header = make(http.Header)
	for _, name := range []string{"Range", "If-Range", "User-Agent", "Accept"} {
		if value := r.Header.Get(name); value != "" {
			request.Header.Set(name, value)
		}
	}
	response, err := transport.RoundTrip(request)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	slog.Info("music_proxy_allowed", "category", site)
	for _, name := range []string{"Accept-Ranges", "Content-Encoding", "Content-Length", "Content-Range", "Content-Type", "ETag", "Last-Modified", "Location"} {
		if value := response.Header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	controller := http.NewResponseController(w)
	touch := func() { controller.SetWriteDeadline(minTime(end, time.Now().Add(idle))) }
	touch()
	w.WriteHeader(response.StatusCode)
	io.Copy(tunnelWriter{w, touch}, response.Body)
}

type idleReadConn struct {
	net.Conn
	end time.Time
}

func (conn idleReadConn) Read(data []byte) (int, error) {
	conn.SetReadDeadline(minTime(conn.end, time.Now().Add(idle)))
	return conn.Conn.Read(data)
}
