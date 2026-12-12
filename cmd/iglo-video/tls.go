package main

import (
	"crypto/tls"
	"log/slog"
	"os"
	"sync"
	"time"
)

type tlsCertificate struct {
	certPath, keyPath string

	mu        sync.Mutex
	cert      *tls.Certificate
	modTimes  [2]time.Time
	nextCheck time.Time
	failed    bool
}

func newTLSCertificate(certPath, keyPath string) (*tlsCertificate, error) {
	c := &tlsCertificate{certPath: certPath, keyPath: keyPath}
	if err := c.check(true); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *tlsCertificate) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !time.Now().Before(c.nextCheck) {
		c.refresh(false)
	}
	return c.cert, nil
}

func (c *tlsCertificate) reload() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refresh(true)
}

func (c *tlsCertificate) refresh(force bool) {
	err := c.check(force)
	if err != nil && !c.failed {
		slog.Warn("Could not reload the video TLS certificate and key")
	}
	c.failed = err != nil
}

func (c *tlsCertificate) check(force bool) error {
	defer func() { c.nextCheck = time.Now().Add(time.Minute) }()
	var modTimes [2]time.Time
	for i, path := range [...]string{c.certPath, c.keyPath} {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		modTimes[i] = info.ModTime()
	}
	if !force && modTimes[0].Equal(c.modTimes[0]) && modTimes[1].Equal(c.modTimes[1]) {
		return nil
	}
	cert, err := tls.LoadX509KeyPair(c.certPath, c.keyPath)
	if err != nil {
		return err
	}
	c.cert, c.modTimes = &cert, modTimes
	return nil
}
