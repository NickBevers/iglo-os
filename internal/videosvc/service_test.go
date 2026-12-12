package videosvc

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"

	"iglo/internal/agent"
	"iglo/internal/apps"
)

type testVideoGuest struct {
	target apps.VideoTarget
	err    error
}

func (g testVideoGuest) VideoGuest(context.Context) (apps.VideoTarget, error) {
	return g.target, g.err
}

func (testVideoGuest) VideoInstalling(context.Context) bool { return false }

type testVideoAgent struct {
	connection agent.VideoConnection
	err        error
	connects   int
	provisions int
}

func (a *testVideoAgent) VideoConnection(context.Context, int) (agent.VideoConnection, error) {
	a.connects++
	return a.connection, a.err
}

func (a *testVideoAgent) ProvisionVideo(context.Context, int, agent.VideoCertificate) error {
	a.provisions++
	return nil
}

func TestConnectCachesFailureForGeneration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		host := &testVideoAgent{err: errors.New("guest offline")}
		s := Service{
			guest: testVideoGuest{target: apps.VideoTarget{VMID: 220, Address: netip.MustParseAddr("192.168.1.220")}},
			agent: host,
		}
		for _, step := range []struct {
			elapsed time.Duration
			want    int
		}{
			{0, 1},
			{14 * time.Second, 1},
			{time.Second, 2},
		} {
			time.Sleep(step.elapsed)
			if _, err := s.connect(t.Context()); err == nil || host.connects != step.want {
				t.Fatalf("got %d agent calls and %v, want %d calls and an error", host.connects, err, step.want)
			}
		}
		s.LifecycleChanged()
		host.connection.Address, host.err = "192.168.1.220", nil
		if _, err := s.connect(t.Context()); err != nil || host.connects != 3 {
			t.Fatalf("got %d agent calls and %v after lifecycle change", host.connects, err)
		}
	})
}

func TestAddressMismatchPreventsRenewal(t *testing.T) {
	target := apps.VideoTarget{VMID: 220, Address: netip.MustParseAddr("192.168.1.220"), ManagerIP: "192.168.1.100"}
	for _, tc := range []struct {
		name, agentAddress string
		guest              testVideoGuest
	}{
		{"Proxmox interface mismatch", target.Address.String(), testVideoGuest{err: apps.VideoAddressError("Proxmox reports a different address.")}},
		{"agent address mismatch", "192.168.1.221", testVideoGuest{target: target}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := &testVideoAgent{connection: agent.VideoConnection{Address: tc.agentAddress}}
			s := Service{guest: tc.guest, agent: host}
			if _, err := s.renew(t.Context()); !isCertificateProblem(err) || host.provisions != 0 {
				t.Fatalf("got %v and %d provisioning calls", err, host.provisions)
			}
			if _, err := s.Status(t.Context()); !isCertificateProblem(err) {
				t.Fatalf("got %v from Status", err)
			}
		})
	}
}

func isCertificateProblem(err error) bool {
	var failure *Error
	return errors.As(err, &failure) && failure.Code == "certificate_problem"
}
