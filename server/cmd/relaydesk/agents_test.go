package main

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	appagent "github.com/kukv/relaydesk/server/internal/app/agent"
	"github.com/kukv/relaydesk/server/internal/config"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// WIF の設定(ルール ID と組織 ID)が無ければ、エージェントは無効(ErrNotFound)になる。暗号化の鍵があっても有効にしない。
func TestNewAgentService_DisabledWithoutFederation(t *testing.T) {
	svc := newAgentService(config.AnthropicConfig{OrganizationID: "org-example"}, appagent.Deps{Enabled: true})
	_, err := svc.Create(context.Background(), user.ID(uuid.New()), workspace.ID(uuid.New()), appagent.CreateInput{Name: "a", DisplayName: "A"})
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("Create err = %v, want ErrNotFound", err)
	}
}
