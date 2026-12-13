package main

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	appagent "github.com/kukv/relaydesk/server/internal/app/agent"
	appagentrun "github.com/kukv/relaydesk/server/internal/app/agentrun"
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

// WIF の設定が無ければ、メンションで run を立てる Dispatcher を渡さない(nil の interface)。揃っていれば渡す。
func TestMentionDispatcher(t *testing.T) {
	if d := mentionDispatcher(config.AnthropicConfig{OrganizationID: "org-example"}, appagentrun.DispatcherDeps{}); d != nil {
		t.Errorf("無効なのに Dispatcher = %#v, want nil", d)
	}
	full := config.AnthropicConfig{FederationRuleID: "fdrl_example", OrganizationID: "org-example"}
	if d := mentionDispatcher(full, appagentrun.DispatcherDeps{}); d == nil {
		t.Error("有効なのに Dispatcher = nil")
	}
}
