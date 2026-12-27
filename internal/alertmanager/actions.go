package alertmanager

import (
	"context"
	"fmt"

	"github.com/USA-RedDragon/metrics-actioner/internal/alertmanager/actions"
	"github.com/USA-RedDragon/metrics-actioner/internal/alertmanager/models"
	"github.com/USA-RedDragon/metrics-actioner/internal/config"
)

type ActionIface interface {
	Execute(ctx context.Context, webhook *models.Webhook, options map[string]string) error
}

func (r *Receiver) FindAction(action string) (ActionIface, error) {
	if action, ok := r.registeredActions[action]; ok {
		return action, nil
	}
	return nil, fmt.Errorf("action not found: %s", action)
}

func findActions() map[string]ActionIface {
	foundActions := make(map[string]ActionIface)
	foundActions[config.ActionRolloutRestartDeployment] = &actions.RolloutRestartDeployment{}
	foundActions[config.ActionSSH] = &actions.SSH{}
	foundActions[config.ActionTalaria] = &actions.Talaria{}
	return foundActions
}
