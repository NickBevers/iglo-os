package apps

import (
	"context"
	"errors"
	"strings"
	"testing"

	"iglo/internal/proxmox"
)

type videoProxmox struct {
	fakeProxmox
	videoInterfaces []proxmox.Interface
}

func (p *videoProxmox) ContainerInterfaces(ctx context.Context, node string, vmid int) ([]proxmox.Interface, error) {
	if vmid == 220 {
		return p.videoInterfaces, nil
	}
	return p.fakeProxmox.ContainerInterfaces(ctx, node, vmid)
}

func TestVideoGuestChecksStaticAddress(t *testing.T) {
	for _, tc := range []struct {
		name, configured string
		interfaces       []proxmox.Interface
		wantError        string
	}{
		{"matching", "192.168.1.220/24", []proxmox.Interface{{Name: "eth0", Inet: "192.168.1.220/24"}}, ""},
		{"different IP", "192.168.1.220/24", []proxmox.Interface{{Name: "eth0", Inet: "192.168.1.221/24"}}, "configured static address"},
		{"different prefix", "192.168.1.220/24", []proxmox.Interface{{Name: "eth0", Inet: "192.168.1.220/25"}}, "configured static address"},
		{"different interface", "192.168.1.220/24", []proxmox.Interface{{Name: "eth1", Inet: "192.168.1.220/24"}}, "configured static address"},
		{"manager address", "192.168.1.50/24", nil, "different from the manager address"},
		{"public address", "8.8.8.8/24", nil, "private static address"},
		{"missing address", "", nil, "private static address"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pve := &videoProxmox{
				fakeProxmox: fakeProxmox{
					resources: []proxmox.Resource{
						{Type: "lxc", Status: "running", Node: "pve", VMID: 100},
						{Type: "lxc", Status: "running", Node: "pve", VMID: 220, Tags: "iglo;video"},
					},
					description: "Video\niglo-video-address: " + tc.configured,
				},
				videoInterfaces: tc.interfaces,
			}
			s := New(Options{Proxmox: pve, SelfVMID: 100})
			target, err := s.VideoGuest(t.Context())
			if tc.wantError != "" {
				var failure VideoAddressError
				if !errors.As(err, &failure) || !strings.Contains(failure.Error(), tc.wantError) {
					t.Fatalf("got %v, want address error containing %q", err, tc.wantError)
				}
				return
			}
			if err != nil || target.Address.String() != "192.168.1.220" || target.VMID != 220 || target.ManagerIP != "192.168.1.50" {
				t.Fatalf("unexpected target %+v, error %v", target, err)
			}
		})
	}
}
