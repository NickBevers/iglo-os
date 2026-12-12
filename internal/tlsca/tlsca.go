// Package tlsca runs a small local certificate authority, because public CAs
// can't issue certificates for .local names.
package tlsca

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	caValidity   = 10 * 365 * 24 * time.Hour
	leafValidity = 90 * 24 * time.Hour
	renewBefore  = 30 * 24 * time.Hour
)

type Authority struct {
	hostname string
	// names are the names in the server certificate: the hostname and the app names below it.
	names   []string
	cert    *x509.Certificate
	key     *ecdsa.PrivateKey
	certPEM []byte

	mu   sync.Mutex
	leaf *tls.Certificate
}

// Load reads the CA from dir, or creates one limited to hostname. The server
// certificate also gets appNames, which must be below hostname, like seerr.iglo.local.
func Load(dir, hostname string, appNames ...string) (*Authority, error) {
	certPath := filepath.Join(dir, "ca.pem")
	keyPath := filepath.Join(dir, "ca-key.pem")

	certPEM, err := os.ReadFile(certPath)
	if errors.Is(err, os.ErrNotExist) {
		if err := create(certPath, keyPath, hostname); err != nil {
			return nil, err
		}
		certPEM, err = os.ReadFile(certPath)
	}
	if err != nil {
		return nil, err
	}

	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}

	certBlock, _ := pem.Decode(certPEM)
	keyBlock, _ := pem.Decode(keyPEM)
	if certBlock == nil || keyBlock == nil {
		return nil, errors.New("invalid CA files in " + dir)
	}

	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return nil, err
	}

	key, err := x509.ParseECPrivateKey(keyBlock.Bytes)
	if err != nil {
		return nil, err
	}

	names := append([]string{hostname}, appNames...)

	return &Authority{hostname: hostname, names: names, cert: cert, key: key, certPEM: certPEM}, nil
}

// CertPEM is the root certificate users install on their devices.
func (a *Authority) CertPEM() []byte {
	return a.certPEM
}

func (a *Authority) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.leaf == nil || LeafNeedsRenewal(a.leaf.Leaf, time.Now()) {
		leaf, err := a.issueLeaf(a.names, nil)
		if err != nil {
			return nil, err
		}
		a.leaf = leaf
	}

	return a.leaf, nil
}

// LeafNeedsRenewal is shared by the manager and app certificate schedules.
func LeafNeedsRenewal(leaf *x509.Certificate, now time.Time) bool {
	return leaf == nil || leaf.NotAfter.Sub(now) <= renewBefore
}

var guestLabel = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

// IssueGuest issues a separate leaf for a guest under the manager hostname.
func (a *Authority) IssueGuest(hostname string, ip net.IP) (certPEM, keyPEM []byte, err error) {
	label, below := strings.CutSuffix(strings.ToLower(hostname), "."+strings.ToLower(a.hostname))
	if !below || !guestLabel.MatchString(label) || ip.To16() == nil || slices.ContainsFunc(a.names, func(name string) bool {
		return strings.EqualFold(name, hostname)
	}) {
		return nil, nil, errors.New("guest certificate requires a separate name below the manager hostname and an IP")
	}
	leaf, err := a.issueLeaf([]string{hostname}, ip)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(leaf.PrivateKey.(*ecdsa.PrivateKey))
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Certificate[0]}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), nil
}

func (a *Authority) issueLeaf(names []string, ip net.IP) (*tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}

	template := &x509.Certificate{
		SerialNumber: randomSerial(),
		Subject:      pkix.Name{CommonName: names[0]},
		DNSNames:     names,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(leafValidity),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}

	if ip != nil {
		template.IPAddresses = []net.IP{ip}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, a.cert, &key.PublicKey, a.key)
	if err != nil {
		return nil, err
	}

	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}

	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, nil
}

func create(certPath, keyPath, hostname string) error {
	if err := os.MkdirAll(filepath.Dir(certPath), 0o700); err != nil {
		return err
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}

	template := &x509.Certificate{
		SerialNumber:          randomSerial(),
		Subject:               pkix.Name{CommonName: "Iglo-OS local CA", Organization: []string{"Iglo-OS"}},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(caValidity),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
		// The CA can only sign for our own hostname, so a leaked key can't be used to fake other sites.
		PermittedDNSDomainsCritical: true,
		PermittedDNSDomains:         []string{hostname},
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return err
	}

	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}

	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return err
	}

	return os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
}

func randomSerial() *big.Int {
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))

	return serial
}
