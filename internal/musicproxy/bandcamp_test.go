package musicproxy

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestBandcampGETUsesHTTPSAndStripsHeaders(t *testing.T) {
	const host = "t4.bcbits.com"
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	certs := x509.NewCertPool()
	certs.AddCert(parsed)
	var calls atomic.Int32
	tlsServer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.TLS == nil || r.TLS.ServerName != host || r.Host != host || r.URL.RequestURI() != "/file?signature=fixture" {
			t.Error("did not preserve the checked HTTPS destination")
		}
		for _, name := range []string{"Proxy-Authorization", "Authorization", "Cookie", "X-Forwarded-For", "Proxy-Connection"} {
			if r.Header.Get(name) != "" {
				t.Errorf("forwarded %s", name)
			}
		}
		if r.Header.Get("Range") != "bytes=0-31" {
			t.Error("did not preserve Range")
		}
		w.Header().Set("Location", "https://other.bcbits.com/next")
		w.WriteHeader(http.StatusFound)
	}))
	tlsServer.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	tlsServer.StartTLS()
	defer tlsServer.Close()

	p := fixtureProxy()
	p.tlsConfig = &tls.Config{RootCAs: certs}
	p.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp" || addr != "1.1.1.1:443" {
			t.Error("did not dial the checked IP")
		}
		return (&net.Dialer{}).DialContext(ctx, network, tlsServer.Listener.Addr().String())
	}
	r := httptest.NewRequest(http.MethodGet, "http://"+host+"/file?signature=fixture", nil)
	r.Header.Set("Proxy-Authorization", authorized())
	for _, name := range []string{"Authorization", "Cookie", "X-Forwarded-For", "Proxy-Connection"} {
		r.Header.Set(name, "strip-me")
	}
	r.Header.Set("Range", "bytes=0-31")
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "https://other.bcbits.com/next" || calls.Load() != 1 {
		t.Fatal("did not return the redirect without following it", w.Code, calls.Load())
	}
}
