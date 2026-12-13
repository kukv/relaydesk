package main

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	appagent "github.com/kukv/relaydesk/server/internal/app/agent"
	"github.com/kukv/relaydesk/server/internal/config"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// 暗号化の鍵が無ければ、型なしの nil の Sealer になり、エージェントは無効(ErrNotFound)になる。
// 型つきの nil が入っていると、無効の判定をすり抜けて Seal で panic する。
func TestNewAgentService_DisabledWithoutKey(t *testing.T) {
	svc, err := newAgentService(config.GitHubConfig{}, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.Create(context.Background(), user.ID(uuid.New()), workspace.ID(uuid.New()), appagent.CreateInput{Name: "a", DisplayName: "A", APIKey: "k"})
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("Create err = %v, want ErrNotFound", err)
	}
	if _, err := svc.APIKey(context.Background(), workspace.ID(uuid.New()), agent.NewID()); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("APIKey err = %v, want ErrNotFound", err)
	}
}
