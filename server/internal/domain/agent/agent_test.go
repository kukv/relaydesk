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
	for _, raw := range []string{"claude-opus-5-6", "claude-sonnet-5-6", "claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5", "claude-fable-5-2"} {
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

func TestParseEffort(t *testing.T) {
	for _, raw := range []string{"low", "medium", "high", "xhigh", "max"} {
		if got, err := agent.ParseEffort(raw); err != nil || string(got) != raw {
			t.Errorf("ParseEffort(%q) = %q, %v", raw, got, err)
		}
	}
	if agent.DefaultEffort != agent.EffortHigh {
		t.Errorf("DefaultEffort = %q", agent.DefaultEffort)
	}
	for _, raw := range []string{"", "ultra"} {
		if _, err := agent.ParseEffort(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("ParseEffort(%q) err = %v, want ErrValidation", raw, err)
		}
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
