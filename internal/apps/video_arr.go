package apps

import (
	"context"
	"errors"
	"net/netip"

	"iglo/internal/agent"
)

type VideoArrTargets struct {
	VideoVMID    int
	MediaVMID    int
	MediaAddress string
}

// VideoArrMediaVMID finds the media guest after Video itself has been removed.
func (s *Service) VideoArrMediaVMID(ctx context.Context) (int, error) {
	_, media, err := s.managedGuest(ctx, agent.MediaStackApp)
	if errors.Is(err, ErrNotInstalled) {
		return 0, nil
	}
	return media.VMID, err
}

// VideoArrVMID finds Video without looking up the media guest.
func (s *Service) VideoArrVMID(ctx context.Context) (int, error) {
	_, video, err := s.runningApp(ctx, agent.VideoApp, agent.VideoApp)
	return video.VMID, err
}

// VideoArrGuests checks the media guest's current eth0 address. The media
// guest can use DHCP even though Video has a static address.
func (s *Service) VideoArrGuests(ctx context.Context) (VideoArrTargets, error) {
	vmid, err := s.VideoArrVMID(ctx)
	if err != nil {
		return VideoArrTargets{}, err
	}
	targets := VideoArrTargets{VideoVMID: vmid}
	_, media, err := s.managedGuest(ctx, agent.MediaStackApp)
	if errors.Is(err, ErrNotInstalled) {
		return targets, nil
	}
	if err != nil {
		return targets, err
	}
	targets.MediaVMID = media.VMID
	if media.Status != "running" {
		return targets, nil
	}
	interfaces, err := s.Proxmox.ContainerInterfaces(ctx, media.Node, media.VMID)
	if err != nil {
		return targets, err
	}
	for _, iface := range interfaces {
		prefix, err := netip.ParsePrefix(iface.Inet)
		if ip := prefix.Addr(); iface.Name == "eth0" && err == nil && ip.Is4() && ip.IsPrivate() {
			targets.MediaAddress = ip.String()
			break
		}
	}
	return targets, nil
}
