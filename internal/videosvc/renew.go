package videosvc

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"time"

	"iglo/internal/agent"
	"iglo/internal/apps"
	"iglo/internal/tlsca"
)

func needsRenewal(connection agent.VideoConnection, roots *x509.CertPool, hostname string, now time.Time) bool {
	block, _ := pem.Decode(connection.Certificate)
	if block == nil {
		return true
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil || tlsca.LeafNeedsRenewal(leaf, now) || len(leaf.IPAddresses) != 1 || leaf.VerifyHostname(connection.Address) != nil {
		return true
	}
	_, err = leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: hostname, CurrentTime: now})
	return err != nil
}

func (s *Service) renew(ctx context.Context) (bool, error) {
	target, err := s.guest.VideoGuest(ctx)
	if err != nil {
		var addressError apps.VideoAddressError
		if errors.As(err, &addressError) {
			return false, videoAddressError(err.Error())
		}
		return false, err
	}
	if !agent.ValidVideoIP(target.Address, target.ManagerIP) {
		return false, videoAddressError("The configured Video address must be private and different from the manager address.")
	}
	connection, err := s.targetConnection(ctx, target)
	if err != nil {
		return false, err
	}
	update := agent.VideoCertificate{ManagerIP: target.ManagerIP}
	renew := needsRenewal(connection, s.roots, s.hostname, time.Now())
	if !renew && target.ManagerIP == connection.ManagerIP {
		return false, nil
	}
	if renew {
		update.Leaf, update.Key, err = s.authority.IssueGuest(s.hostname, net.IP(target.Address.AsSlice()))
		if err != nil {
			return false, err
		}
		update.CA = s.authority.CertPEM()
	}
	if err := s.agent.ProvisionVideo(ctx, target.VMID, update); err != nil {
		return false, err
	}
	s.generation.Add(1)
	s.changed()
	return true, nil
}

// Run provisions a new guest and checks installed leaves once an hour. While
// an installer waits for HTTPS, failures retry before its readiness deadline.
func (s *Service) Run(ctx context.Context) {
	go s.watchScans(ctx)
	go s.watchArr(ctx)
	tick := time.NewTimer(0)
	defer tick.Stop()
	var lastRecovery time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.spawn:
		case <-s.recover:
			if time.Since(lastRecovery) < 30*time.Second {
				continue
			}
			lastRecovery = time.Now()
			s.connection.forget()
		}
		check, cancel := context.WithTimeout(ctx, 22*time.Second)
		installing := s.guest.VideoInstalling(check)
		provisioned, err := s.renew(check)
		cancel()
		tick.Stop()
		interval := time.Hour
		if installing && !provisioned {
			interval = 5 * time.Second
		} else if err != nil && !errors.Is(err, apps.ErrNotInstalled) && !errors.Is(err, apps.ErrNotRunning) {
			s.logger.Warn("Could not provision Video HTTPS", "error", err)
			interval = 5 * time.Minute
		}
		tick.Reset(interval)
	}
}
