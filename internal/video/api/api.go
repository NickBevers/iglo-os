// Package api serves the device and manager sides of Video API v1.
package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"iglo/internal/video"
	"iglo/internal/video/scan"
	"iglo/internal/video/store"
)

const prefix = "/api/v1"

type Config struct {
	Store             *store.Store
	Scanner           *scan.Scanner
	DatabasePath      string
	ControlCredential string
	PairingKey        [32]byte
	ShareID           string
	ShareLabel        string
	Logger            *slog.Logger
}

type Server struct {
	store        *store.Store
	scanner      *scan.Scanner
	controlHash  [32]byte
	pairingKey   [32]byte
	shareID      string
	shareLabel   string
	logger       *slog.Logger
	catalogue    *catalogueRead
	lan, control *http.ServeMux

	starts, proofs, approvals, controlFailures limiter
	artworkSlots                               chan struct{}
	artworkCache                               artworkCache
	artworkMu                                  sync.Mutex
	artworkForeground                          int
	cancelArtworkWarm                          context.CancelFunc

	// Serializes store operations that also change ownership of handles.
	mutation sync.Mutex
	sessions map[string]*retained
	closed   bool
}

func New(c Config) (*Server, error) {
	if c.Store == nil || c.Scanner == nil || c.DatabasePath == "" ||
		c.PairingKey == [32]byte{} || c.ControlCredential == "" || strings.ContainsAny(c.ControlCredential, " \t\r\n") {
		return nil, video.ErrInvalidRequest
	}
	read, err := openCatalogueRead(c.DatabasePath)
	if err != nil {
		return nil, err
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	if c.ShareLabel == "" {
		c.ShareLabel = "Videos"
	}
	if c.ShareID == "" {
		c.ShareID = video.Revision("sh", c.DatabasePath)
	}
	s := &Server{
		store: c.Store, scanner: c.Scanner, catalogue: read,
		controlHash: sha256.Sum256([]byte(c.ControlCredential)),
		pairingKey:  c.PairingKey, shareID: c.ShareID, shareLabel: c.ShareLabel, logger: c.Logger,
		lan: http.NewServeMux(), control: http.NewServeMux(),
		sessions: make(map[string]*retained), artworkSlots: make(chan struct{}, 2),
		artworkCache: artworkCache{dir: filepath.Join(filepath.Dir(c.DatabasePath), "artwork-cache"), limit: 256 << 20},
	}
	s.routes()
	s.scanner.SetArtworkWarmer(s.warmArtwork)
	return s, nil
}

func (s *Server) LAN() http.Handler     { return s.listener(s.lan) }
func (s *Server) Control() http.Handler { return s.listener(s.control) }

type streamConnKey struct{}

// ConnContext lets a released HTTP/1 stream close its underlying TLS transport.
func ConnContext(ctx context.Context, conn net.Conn) context.Context {
	if secure, ok := conn.(*tls.Conn); ok {
		return context.WithValue(ctx, streamConnKey{}, secure.NetConn())
	}
	return ctx
}

func streamConnection(r *http.Request) net.Conn {
	// HTTP/1 TLS shutdown can reset the deadline to send a close alert.
	// HTTP/2 uses a per-stream deadline and shares the transport.
	if r.ProtoMajor != 1 {
		return nil
	}
	conn, _ := r.Context().Value(streamConnKey{}).(net.Conn)
	return conn
}

type access int

const (
	public access = iota
	device
	control
)

type request struct {
	http.ResponseWriter
	*http.Request
	query      url.Values
	scope      store.Scope
	auth       access
	itemID     string
	retryAfter int
}

type handler func(*request) error

func (s *Server) route(method, path string, auth access, keys string, fn handler) {
	mux := s.lan
	if auth == control {
		mux = s.control
	}
	mux.HandleFunc(method+" "+prefix+path, func(w http.ResponseWriter, r *http.Request) {
		req := &request{ResponseWriter: w, Request: r, auth: auth}
		if sw, ok := w.(*loggedResponse); ok {
			sw.request = req
		}
		if auth != public {
			w.Header().Set("Vary", "Authorization")
		}
		if err := s.authorize(req); err != nil {
			req.fail(err)
			return
		}
		for _, name := range []string{"item_id", "series_id", "season_id", "library_id", "device_id", "stream_id", "import_id"} {
			if value := r.PathValue(name); value != "" && !validID(value) {
				req.fail(video.ErrNotFound)
				return
			}
		}
		if len(r.URL.RawQuery) > 4096 {
			req.fail(video.ErrInvalidRequest)
			return
		}
		var err error
		req.query, err = url.ParseQuery(r.URL.RawQuery)
		if err != nil || !validQuery(req.query, keys) {
			req.fail(video.ErrInvalidRequest)
			return
		}
		req.itemID = r.PathValue("item_id")
		if err := fn(req); err != nil {
			req.fail(err)
		}
	})
}

func (s *Server) listener(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		out := &loggedResponse{ResponseWriter: w}
		pattern := ""
		defer func() {
			args := []any{"method", logMethod(r.Method), "route", pattern, "status", out.status, "duration", time.Since(start)}
			if out.request != nil && out.request.itemID != "" && out.status >= 200 && out.status < 400 {
				args = append(args, "item_id", out.request.itemID)
			}
			s.logger.Info("Video request", args...)
		}()
		w.Header().Set("Cache-Control", "no-store")
		if r.TLS != nil && safePath(r) {
			_, pattern = mux.Handler(r)
			if pattern != "" {
				mux.ServeHTTP(out, r)
				return
			}
		}
		(&request{ResponseWriter: out, Request: r}).fail(video.ErrNotFound)
	})
}

type loggedResponse struct {
	http.ResponseWriter
	status  int
	request *request
}

func (w *loggedResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *loggedResponse) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w *loggedResponse) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}

func logMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodDelete:
		return method
	default:
		return "other"
	}
}

func safePath(r *http.Request) bool {
	// Match each decoded segment independently so a wildcard still gets checked
	// when a caller escapes a slash. Reject paths ServeMux would redirect.
	if strings.Contains(r.URL.EscapedPath(), "//") {
		return false
	}
	for part := range strings.SplitSeq(r.URL.EscapedPath(), "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

func validID(s string) bool {
	if len(s) == 0 || len(s) > 256 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func validQuery(values url.Values, keys string) bool {
	for key, value := range values {
		if len(value) != 1 || !strings.Contains(" "+keys+" ", " "+key+" ") ||
			strings.ContainsAny(key, " \t\r\n") || key == "" || value[0] == "" {
			return false
		}
	}
	return true
}

func (r *request) Header() http.Header         { return r.ResponseWriter.Header() }
func (r *request) Write(p []byte) (int, error) { return r.ResponseWriter.Write(p) }

func bearer(r *http.Request) string {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return ""
	}
	scheme, token, _ := strings.Cut(values[0], " ")
	if !strings.EqualFold(scheme, "Bearer") || len(token) > 1024 || strings.ContainsAny(token, " \t,") {
		return ""
	}
	return token
}

func sourceIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return "unknown"
	}
	return host
}

func sourceKey(r *http.Request) string {
	host := sourceIP(r)
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return "unknown"
	}
	addr = addr.Unmap()
	if addr.Is6() {
		return netip.PrefixFrom(addr, 64).Masked().String()
	}
	return addr.String()
}

func (s *Server) authorize(r *request) error {
	switch r.auth {
	case device:
		token := bearer(r.Request)
		if token == "" {
			return video.ErrUnauthorized
		}
		scope, err := s.store.Authenticate(r.Context(), sha256.Sum256([]byte(token)))
		r.scope = scope
		return err
	case control:
		ip := sourceKey(r.Request)
		if retry := s.controlFailures.blocked(ip, 5); retry != 0 {
			r.retryAfter = retry
			return video.ErrRateLimited
		}
		hash := sha256.Sum256([]byte(bearer(r.Request)))
		if subtle.ConstantTimeCompare(hash[:], s.controlHash[:]) == 1 {
			return nil
		}
		return r.limit(&s.controlFailures, ip, 5, time.Minute, video.ErrUnauthorized)
	default:
		return nil
	}
}

func readBody(r *request, dst any) error {
	return readBodyLimit(r, dst, 8192)
}

func readBodyLimit(r *request, dst any, limit int64) error {
	mediaType, _, err := mime.ParseMediaType(r.Request.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return video.ErrInvalidRequest
	}
	body := http.MaxBytesReader(r.ResponseWriter, r.Body, limit)
	defer body.Close()
	d := json.NewDecoder(body)
	first, err := d.Token()
	if err != nil || first != json.Delim('{') {
		return video.ErrInvalidRequest
	}
	allowed := make(map[string]bool)
	for field := range reflect.TypeOf(dst).Elem().Fields() {
		allowed[field.Tag.Get("json")] = true
	}
	fields := make(map[string]json.RawMessage)
	for d.More() {
		token, err := d.Token()
		if err != nil {
			return video.ErrInvalidRequest
		}
		key, ok := token.(string)
		if !ok || !allowed[key] || fields[key] != nil {
			return video.ErrInvalidRequest
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil || string(value) == "null" {
			return video.ErrInvalidRequest
		}
		fields[key] = value
	}
	if _, err := d.Token(); err != nil || d.Decode(new(any)) != io.EOF {
		return video.ErrInvalidRequest
	}
	data, _ := json.Marshal(fields)
	d = json.NewDecoder(strings.NewReader(string(data)))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return video.ErrInvalidRequest
	}
	return nil
}

func (r *request) json(status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		http.Error(r.ResponseWriter, "The video service could not encode the response.", http.StatusInternalServerError)
		return
	}
	body = append(body, '\n')
	r.Header().Set("Content-Type", "application/json; charset=utf-8")
	r.Header().Set("Content-Length", strconv.Itoa(len(body)))
	r.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = r.Write(body)
	}
}

type apiError struct {
	status  int
	message string
	state   string
}

var errorDetails = map[error]apiError{
	video.ErrInvalidRequest:  {400, "Check the request fields.", ""},
	video.ErrInvalidCursor:   {400, "This cursor does not match the request.", ""},
	video.ErrUnauthorized:    {401, "Pair this device to continue.", "signed_out"},
	video.ErrDeviceRevoked:   {401, "Pair this device again to continue.", "signed_out"},
	video.ErrNotFound:        {404, "The requested resource was not found.", ""},
	video.ErrPairingNotFound: {404, "The pairing challenge was not found.", ""},
	video.ErrArtworkMissing:  {404, "This item has no artwork of that kind.", ""},
	video.ErrPairingPending:  {409, "Wait for pairing approval.", "pairing_pending"},
	video.ErrPairingConflict: {409, "This pairing conflicts with an earlier approval.", ""},
	video.ErrImportConflict:  {409, "This import ID already has another request.", ""},
	video.ErrImportNotFound:  {404, "This import was not found.", ""},
	video.ErrImportTooLarge:  {413, "This import has too many entries or matches.", ""},
	video.ErrEventConflict:   {409, "This event conflicts with an earlier event.", ""},
	video.ErrSessionClosed:   {409, "Request fresh playback information.", ""},
	video.ErrStartRequired:   {409, "Send the start event first.", ""},
	video.ErrPairingExpired:  {410, "Start a new pairing challenge.", ""},
	video.ErrCursorExpired:   {410, "Start again from the first page.", ""},
	video.ErrMediaChanged:    {410, "Request fresh playback information.", ""},
	errOutsideRange:          {416, "The byte range is outside the file.", ""},
	video.ErrRateLimited:     {429, "Wait before trying again.", ""},
	video.ErrScanInProgress:  {503, "The first library scan is still running.", "scanning"},
}

func (r *request) fail(err error) {
	code, details := "internal_error", apiError{500, "The video service could not complete the request.", ""}
	reason := ""
	var unavailable video.Unavailable
	if errors.As(err, &unavailable) {
		reason = unavailable.Reason
		code, details = "library_unavailable", apiError{503, "The Videos share cannot be read.", "unavailable"}
		if reason == "mount_missing" {
			details.message = "The Videos share is not mounted."
		}
	} else {
		for kind, info := range errorDetails {
			if errors.Is(err, kind) {
				code, details = kind.Error(), info
				break
			}
		}
	}
	r.Header().Set("Cache-Control", "no-store")
	if details.status == 401 {
		r.Header().Set("WWW-Authenticate", "Bearer")
		if r.auth == control {
			details.state, details.message = "", "Manager authentication is required."
		}
	}
	if details.status == 429 {
		if r.retryAfter == 0 {
			r.retryAfter = 2
		}
		r.Header().Set("Retry-After", secondsString(r.retryAfter))
	}
	body := map[string]any{"error": map[string]string{"code": code, "message": details.message}}
	if reason != "" {
		body["error"].(map[string]string)["reason"] = reason
	}
	if details.state != "" {
		body["state"] = details.state
	}
	r.json(details.status, body)
}

// Run expires media handles and old store records until ctx is canceled.
func (s *Server) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.prune(ctx, now)
		}
	}
}

func (s *Server) Close() error {
	s.mutation.Lock()
	defer s.mutation.Unlock()
	s.closed = true
	for id := range s.sessions {
		s.release(id)
	}
	return s.catalogue.Close()
}
