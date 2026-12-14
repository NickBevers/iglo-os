package apps

import (
	"context"
	"errors"

	"iglo/internal/agent"
)

func (s *Service) FDroidRepository(ctx context.Context) (agent.FDroidRepository, error) {
	_, guest, err := s.runningApp(ctx, agent.FDroidApp, agent.FDroidApp)
	if err != nil {
		return agent.FDroidRepository{}, err
	}
	client, ok := s.Agent.(interface {
		FDroidRepository(context.Context, int) (agent.FDroidRepository, error)
	})
	if !ok {
		return agent.FDroidRepository{}, errors.New("update the host agent to read the F-Droid repository")
	}
	return client.FDroidRepository(ctx, guest.VMID)
}
