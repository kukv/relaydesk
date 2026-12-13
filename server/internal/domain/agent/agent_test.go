package agent_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
)

func TestNewName(t *testing.T) {
	for _, raw := range []string{"coder", "a-1", "0", strings.Repeat("a", 32)} {
		if got, err := agent.NewName(raw); err != nil || string(got) != raw {
			t.Errorf("NewName(%q) = %q, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"Coder", "-a", "", strings.Repeat("a", 33), "a b", "あ"} {
		if _, err := agent.NewName(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewName(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

func TestParseModel(t *testing.T) {
	for _, raw := range []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5", "claude-fable-5-2"} {
		if got, err := agent.ParseModel(raw); err != nil || string(got) != raw {
			t.Errorf("ParseModel(%q) = %q, %v", raw, got, err)
		}
	}
	if agent.DefaultModel != agent.ModelOpus55 {
		t.Errorf("DefaultModel = %q", agent.DefaultModel)
	}
	if _, err := agent.ParseModel("gpt-5"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want ErrValidation", err)
	}
}

func TestNewInstructions(t *testing.T) {
	for _, raw := range []string{"", strings.Repeat("あ", 20000)} {
		if _, err := agent.NewInstructions(raw); err != nil {
			t.Errorf("NewInstructions(len %d) err = %v", len(raw), err)
		}
	}
	if _, err := agent.NewInstructions(strings.Repeat("あ", 20001)); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("err = %v, want ErrValidation", err)
	}
}

func TestNewAPIKey(t *testing.T) {
	got, err := agent.NewAPIKey("  sk-x  ")
	if err != nil || got != "sk-x" {
		t.Errorf("got %q, %v", got, err)
	}
	if _, err := agent.NewAPIKey(strings.Repeat("k", 512)); err != nil {
		t.Errorf("512 chars should be valid: %v", err)
	}
	for _, raw := range []string{"", "   ", "sk secret-zzz", "sk\tsecret-zzz", strings.Repeat("k", 513)} {
		_, err := agent.NewAPIKey(raw)
		if !errors.Is(err, domain.ErrValidation) {
			t.Errorf("NewAPIKey(len %d) err = %v, want ErrValidation", len(raw), err)
			continue
		}
		if strings.Contains(err.Error(), "secret-zzz") {
			t.Errorf("error leaks input: %v", err)
		}
	}
}

func TestAgent_Principal(t *testing.T) {
	a := agent.Agent{ID: agent.NewID()}
	p := a.Principal()
	if p.Kind != principal.KindAgent || p.ID.String() != a.ID.String() {
		t.Errorf("got %+v", p)
	}
	if _, err := agent.ParseID("x"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("ParseID err = %v", err)
	}
}
