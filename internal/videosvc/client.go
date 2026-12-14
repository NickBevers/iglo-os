// Package videosvc manages the optional Video guest from the manager.
package videosvc

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"iglo/internal/agent"
	"iglo/internal/video"
)

type Error struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"error"`
	Reason  string `json:"reason,omitempty"`
	Retry   int    `json:"-"`
}

func (e *Error) Error() string { return e.Message }

func shareError(reason string) *Error {
	message := "Check the Videos share in Storage and the selected library folders."
	switch reason {
	case "mount_missing":
		message = "The Videos share is not mounted. Reconnect it in Storage."
	case "share_unreachable":
		message = "The Videos share cannot be read. Check the NAS and reconnect the share in Storage."
	case "scan_failed":
		message = "The library scan failed. Check the Videos share and the Video service log."
	default:
		reason = ""
	}
	return &Error{Status: 503, Code: "library_unavailable", Message: message, Reason: reason}
}

func serviceDown() *Error {
	return &Error{Status: 503, Code: "service_down", Message: "Video did not answer. Check that the Video guest is running and that port 8792 allows the manager."}
}

func certificateError() *Error {
	return &Error{Status: 502, Code: "certificate_problem", Message: "Video HTTPS verification failed. Check the guest address and the manager CA. Iglo-OS will retry provisioning."}
}

type Client struct {
	http *http.Client
	dev  bool
}

func NewClient(roots *x509.CertPool, hostname string, dev bool) *Client {
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	transport := &http.Transport{
		DialContext:         dialer.DialContext,
		TLSHandshakeTimeout: 3 * time.Second, IdleConnTimeout: 45 * time.Second, MaxIdleConnsPerHost: 2,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12, RootCAs: roots,
			VerifyConnection: func(conn tls.ConnectionState) error {
				return conn.PeerCertificates[0].VerifyHostname(hostname)
			},
		},
	}
	if dev {
		// The mock serves on loopback with a leaf for the simulated LAN address.
		transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			_, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port))
		}
	}
	return &Client{
		dev: dev,
		http: &http.Client{Transport: transport, Timeout: 8 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

func (c *Client) call(ctx context.Context, guest agent.VideoConnection, method, path string, input, output any) error {
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return &Error{Status: 400, Code: "invalid_request", Message: "Check the Video request fields."}
		}
		if len(data) > video.ImportMaxBytes {
			return &Error{Status: 413, Code: "import_too_large", Message: "This Jellyfin import exceeds the batch limit."}
		}
		body = bytes.NewReader(data)
	}
	res, err := c.controlRequest(ctx, guest, method, path, body, "")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var limit int64 = 1 << 20
	if strings.HasPrefix(path, "import") {
		limit = 12 << 20
	}
	data := io.LimitReader(res.Body, limit)
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return controlError(res, data, strings.HasPrefix(path, "catalogue/"))
	}
	if err := json.NewDecoder(data).Decode(output); err != nil {
		return badResponse()
	}
	return nil
}

func (c *Client) controlRequest(ctx context.Context, guest agent.VideoConnection, method, path string, body io.Reader, etag string) (*http.Response, error) {
	ip, err := netip.ParseAddr(guest.Address)
	if err != nil || !ip.Is4() || !ip.IsPrivate() || guest.Credential == "" {
		return nil, serviceDown()
	}
	port := agent.VideoControlPort
	if c.dev && guest.DevPort > 0 && guest.DevPort <= 65535 {
		port = guest.DevPort
	}
	path, query, _ := strings.Cut(path, "?")
	req, err := http.NewRequestWithContext(ctx, method, "https://"+net.JoinHostPort(ip.String(), strconv.Itoa(port))+"/api/v1/control/"+path, body)
	if err != nil {
		return nil, serviceDown()
	}
	req.URL.RawQuery = query
	req.Header.Set("Authorization", "Bearer "+guest.Credential)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	res, err := c.http.Do(req)
	if err != nil {
		var verification *tls.CertificateVerificationError
		var hostname x509.HostnameError
		if errors.As(err, &verification) || errors.As(err, &hostname) {
			return nil, certificateError()
		}
		return nil, serviceDown()
	}
	return res, nil
}

func badResponse() *Error {
	return &Error{Status: 502, Code: "bad_response", Message: "Video returned an unreadable response. Check that the guest is up to date."}
}

func missingControlRoute() *Error {
	return &Error{Status: 502, Code: "control_route_missing", Message: "The Video control route is missing. Update Video from Apps."}
}

func variesByAuthorization(headers http.Header) bool {
	for _, value := range headers.Values("Vary") {
		for token := range strings.SplitSeq(value, ",") {
			if strings.EqualFold(strings.TrimSpace(token), "Authorization") {
				return true
			}
		}
	}
	return false
}

func controlError(res *http.Response, data io.Reader, catalogue bool) *Error {
	var response struct {
		Error struct {
			Code, Reason string
		}
	}
	_ = json.NewDecoder(data).Decode(&response)
	code := response.Error.Code
	switch code {
	case "library_unavailable":
		return shareError(response.Error.Reason)
	case "invalid_request":
		return &Error{Status: 400, Code: code, Message: "Check the Video request fields."}
	case "not_found":
		if catalogue {
			// Video adds Vary before handling any registered control route.
			// An older guest returns the same 404 envelope before routing.
			if res.StatusCode == http.StatusNotFound && !variesByAuthorization(res.Header) {
				return missingControlRoute()
			}
			return &Error{Status: 404, Code: code, Message: "The Video library, item or viewer was not found."}
		}
		return &Error{Status: 404, Code: code, Message: "The selected viewer or device no longer exists."}
	case "invalid_cursor":
		return &Error{Status: 400, Code: code, Message: "This cursor does not match the request."}
	case "cursor_expired":
		return &Error{Status: 410, Code: code, Message: "Start again from the first page."}
	case "scan_in_progress":
		return &Error{Status: 503, Code: code, Message: "The first library scan is still running."}
	case "artwork_missing":
		return &Error{Status: 404, Code: code, Message: "This item has no artwork of that kind."}
	case "import_conflict":
		return &Error{Status: 409, Code: code, Message: "This import ID already has another request. Run a new preview."}
	case "import_not_found":
		return &Error{Status: 404, Code: code, Message: "This import was not found."}
	case "import_too_large":
		return &Error{Status: 413, Code: code, Message: "This Jellyfin import exceeds the batch limit."}
	case "pairing_not_found", "pairing_expired", "pairing_conflict":
		status := map[string]int{"pairing_not_found": 404, "pairing_expired": 410, "pairing_conflict": 409}[code]
		return &Error{Status: status, Code: code, Message: "Check the pairing code or start a new pairing on the device."}
	case "rate_limited":
		retry, _ := strconv.Atoi(res.Header.Get("Retry-After"))
		return &Error{Status: 429, Code: code, Message: "Wait before trying again.", Retry: retry}
	case "unauthorized":
		return &Error{Status: 502, Code: "control_unauthorized", Message: "Video rejected the manager credential. Check the private control file in the guest."}
	default:
		if res.StatusCode == 404 || res.StatusCode == 405 {
			return missingControlRoute()
		}
		return serviceDown()
	}
}

type Items[T any] struct {
	Items []T `json:"items"`
}

type Pairing struct {
	ID         string `json:"pairing_id"`
	Code       string `json:"code"`
	Label      string `json:"device_label"`
	SourceIP   string `json:"source_ip"`
	AgeSeconds int64  `json:"age_seconds"`
}

type ApproveRequest struct {
	PairingID string `json:"pairing_id"`
	Code      string `json:"code"`
	ViewerID  string `json:"viewer_id"`
}

type Viewer struct {
	ID         string   `json:"id,omitempty"`
	Label      string   `json:"label"`
	LibraryIDs []string `json:"library_ids"`
}

type DeviceGrant struct {
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	ViewerID   string   `json:"viewer_id"`
	LibraryIDs []string `json:"library_ids"`
}

type Device struct {
	DeviceGrant
	PairedAt  time.Time  `json:"paired_at"`
	RevokedAt *time.Time `json:"revoked_at"`
}

type Approval struct {
	Status    string      `json:"status"`
	PairingID string      `json:"pairing_id"`
	Device    DeviceGrant `json:"device"`
	Viewer    Viewer      `json:"viewer"`
}

type Revocation struct {
	Device Device `json:"device"`
}

type ViewerResult struct {
	Viewer Viewer `json:"viewer"`
}

type QueuedScan struct {
	ID     string `json:"scan_id"`
	Status string `json:"status"`
}

type ActiveScan struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	StartedAt time.Time `json:"started_at"`
}

type ScanResult struct {
	ID         string    `json:"id"`
	Outcome    string    `json:"outcome"`
	Reason     *string   `json:"reason"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
}

type Share struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Access string `json:"access"`
}

type Status struct {
	State      string          `json:"state"`
	Reason     *string         `json:"reason"`
	Share      Share           `json:"share"`
	Snapshot   *string         `json:"snapshot"`
	Libraries  []video.Library `json:"libraries"`
	ActiveScan *ActiveScan     `json:"active_scan"`
	LastScan   *ScanResult     `json:"last_scan"`
	Address    string          `json:"address"`
	Hostname   string          `json:"hostname"`
	Port       int             `json:"port"`
	Error      string          `json:"error,omitempty"`
}
