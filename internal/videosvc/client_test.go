package videosvc

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"iglo/internal/agent"
	"iglo/internal/tlsca"
)

const videoHostname = "video.iglo.local"

func testAuthority(t *testing.T) (*tlsca.Authority, *x509.CertPool) {
	t.Helper()
	ca, err := tlsca.Load(t.TempDir(), "iglo.local")
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca.CertPEM()) {
		t.Fatal("invalid CA")
	}
	return ca, roots
}

func TestClientVerifiesTLSAndUsesControlCredential(t *testing.T) {
	ca, roots := testAuthority(t)
	leaf, key, err := ca.IssueGuest(videoHostname, net.ParseIP("192.168.1.220"))
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tls.X509KeyPair(leaf, key)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/control/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private-control" {
			t.Error("manager control header missing")
			w.WriteHeader(401)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"state": "ok", "credential": "private-control"})
	})
	mux.HandleFunc("POST /api/v1/control/rescan", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(503)
		_, _ = w.Write([]byte(`{"error":{"code":"library_unavailable","reason":"mount_missing","message":"private-control"}}`))
	})
	upstream := httptest.NewUnstartedServer(mux)
	upstream.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	upstream.StartTLS()
	t.Cleanup(upstream.Close)
	_, rawPort, err := net.SplitHostPort(upstream.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(rawPort)
	guest := agent.VideoConnection{Address: "192.168.1.220", DevPort: port, Credential: "private-control"}
	client := NewClient(roots, videoHostname, true)
	var status Status
	if err := client.call(t.Context(), guest, "GET", "status", nil, &status); err != nil || status.State != "ok" {
		t.Fatalf("status %#v, error %v", status, err)
	}
	var queued QueuedScan
	err = client.call(t.Context(), guest, "POST", "rescan", nil, &queued)
	var failure *Error
	if !errors.As(err, &failure) || failure.Code != "library_unavailable" || failure.Reason != "mount_missing" || failure.Message == "private-control" {
		t.Fatalf("unexpected share error %v", err)
	}
	for _, client := range []*Client{
		NewClient(x509.NewCertPool(), videoHostname, true),
		NewClient(roots, "other.iglo.local", true),
	} {
		err := client.call(context.Background(), guest, "GET", "status", nil, &status)
		if !errors.As(err, &failure) || failure.Code != "certificate_problem" {
			t.Fatalf("unexpected TLS error %v", err)
		}
	}
}

func TestRenewalDecision(t *testing.T) {
	ca, roots := testAuthority(t)
	leaf, _, err := ca.IssueGuest(videoHostname, net.ParseIP("192.168.1.220"))
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(leaf)
	if block == nil {
		t.Fatal("missing leaf PEM")
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	guest := agent.VideoConnection{Address: "192.168.1.220", Certificate: leaf}
	cutoff := certificate.NotAfter.Add(-30 * 24 * time.Hour)
	if needsRenewal(guest, roots, videoHostname, cutoff.Add(-time.Second)) {
		t.Fatal("renewed before 30 days remained")
	}
	if !needsRenewal(guest, roots, videoHostname, cutoff) {
		t.Fatal("did not renew with 30 days left")
	}
	if !needsRenewal(guest, x509.NewCertPool(), videoHostname, time.Now()) {
		t.Fatal("did not renew after CA change")
	}
	guest.Address = "192.168.1.221"
	if !needsRenewal(guest, roots, videoHostname, time.Now()) {
		t.Fatal("did not renew after the guest's IP changed")
	}
}
