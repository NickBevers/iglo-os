package apps

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync"

	"iglo/internal/agent"
	"iglo/internal/events"
	"iglo/internal/proxmox"
)

func (s *Service) videoBudget(ctx context.Context) error {
	return s.guestBudget(ctx, "Video", agent.VideoMemoryMiB)
}

type VideoAddressError string

func (e VideoAddressError) Error() string { return string(e) }

type VideoTarget struct {
	VMID      int
	Address   netip.Addr
	ManagerIP string
}

func (s *Service) VideoGuest(ctx context.Context) (VideoTarget, error) {
	_, guest, err := s.runningApp(ctx, agent.VideoApp, agent.VideoApp)
	if err != nil {
		return VideoTarget{}, err
	}
	description, err := s.Proxmox.ContainerDescription(ctx, guest.Node, guest.VMID)
	if err != nil {
		return VideoTarget{}, VideoAddressError("Could not read the Video static address from Proxmox.")
	}
	address := agent.VideoAddress(description)
	if !address.IsValid() {
		return VideoTarget{}, VideoAddressError("The Video guest has no private static address recorded in Proxmox.")
	}
	var managerIP string
	var interfaces []proxmox.Interface
	var managerErr, interfaceErr error
	var checks sync.WaitGroup
	checks.Go(func() {
		managerIP, managerErr = s.videoManagerIP(ctx, address.Addr())
	})
	checks.Go(func() {
		interfaces, interfaceErr = s.Proxmox.ContainerInterfaces(ctx, guest.Node, guest.VMID)
	})
	checks.Wait()
	if managerErr != nil {
		return VideoTarget{}, VideoAddressError(managerErr.Error())
	}
	if interfaceErr != nil {
		return VideoTarget{}, VideoAddressError("Could not verify the Video guest network interface in Proxmox.")
	}
	// Proxmox returns the interface name and IPv4 prefix from the running
	// network namespace. Checked against pve-container 7d99e49 on 11 December 2026.
	for _, iface := range interfaces {
		reported, err := netip.ParsePrefix(iface.Inet)
		if iface.Name == "eth0" && err == nil && reported == address {
			return VideoTarget{VMID: guest.VMID, Address: address.Addr(), ManagerIP: managerIP}, nil
		}
	}
	return VideoTarget{}, VideoAddressError(fmt.Sprintf("Proxmox does not report the configured static address %s on Video's eth0 interface.", address))
}

func (s *Service) videoManagerIP(ctx context.Context, address netip.Addr) (string, error) {
	resources, err := s.Proxmox.Resources(ctx)
	if err != nil {
		return "", err
	}
	for _, guest := range resources {
		if guest.Type != "lxc" || guest.VMID != s.SelfVMID {
			continue
		}
		interfaces, err := s.Proxmox.ContainerInterfaces(ctx, guest.Node, guest.VMID)
		if err != nil {
			break
		}
		var managerIP string
		for _, iface := range interfaces {
			prefix, err := netip.ParsePrefix(iface.Inet)
			ip := prefix.Addr()
			if err != nil || iface.Name == "lo" || !ip.Is4() || !ip.IsGlobalUnicast() {
				continue
			}
			if !agent.ValidVideoIP(address, ip.String()) {
				return "", errors.New("Choose a private Video address different from the manager address.")
			}
			if managerIP == "" {
				managerIP = ip.String()
			}
		}
		if managerIP != "" {
			return managerIP, nil
		}
		break
	}
	return "", errors.New("Could not verify the manager's LAN address in Proxmox.")
}

func (s *Service) checkVideoAnswers(ctx context.Context, answers *agent.VideoAnswers) error {
	if err := answers.Validate(); err != nil {
		return err
	}
	address, _ := netip.ParsePrefix(answers.Address)
	managerIP, err := s.videoManagerIP(ctx, address.Addr())
	if err != nil {
		return fmt.Errorf("%w: %w", agent.ErrInvalidAnswers, err)
	}
	answers.ManagerIP = managerIP
	return s.videoBudget(ctx)
}

func (s *Service) VideoInstalling(ctx context.Context) bool {
	status, err := s.Agent.AppInstallStatus(ctx)
	return err == nil && status.App == agent.VideoApp && status.State == agent.UpgradeRunning && status.Action != agent.ActionRemove
}

func (s *Service) videoChanged() {
	if s.VideoChanged != nil {
		s.VideoChanged()
	}
	s.Changed(events.Video)
}
