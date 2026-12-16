package agentrun_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

func subtaskInputs(n int) []agentrun.ProposedSubtaskInput {
	out := make([]agentrun.ProposedSubtaskInput, n)
	for i := range out {
		out[i] = agentrun.ProposedSubtaskInput{Title: "タイトル", Body: "本文"}
	}
	return out
}

func TestNewProposedSubtasks(t *testing.T) {
	order := []int{2, 1}
	raw := subtaskInputs(3)
	raw[1].After = []int{1}
	raw[2].After = order
	got, err := agentrun.NewProposedSubtasks(raw)
	if err != nil || len(got) != 3 {
		t.Fatalf("NewProposedSubtasks = %+v, %v", got, err)
	}
	if got[0].After != nil || !reflect.DeepEqual(got[1].After, []int{1}) || !reflect.DeepEqual(got[2].After, []int{1, 2}) {
		t.Errorf("After = %v, %v, %v", got[0].After, got[1].After, got[2].After)
	}
	if !reflect.DeepEqual(order, []int{2, 1}) {
		t.Errorf("caller slice mutated: %v", order)
	}
	if got[0].Title.String() != "タイトル" || got[0].Body.String() != "本文" {
		t.Errorf("title/body = %q, %q", got[0].Title, got[0].Body)
	}

	long := subtaskInputs(2)
	long[0].Body = strings.Repeat("あ", 10000)
	for name, in := range map[string][]agentrun.ProposedSubtaskInput{"two": subtaskInputs(2), "ten": subtaskInputs(10), "10000 chars": long} {
		if _, err := agentrun.NewProposedSubtasks(in); err != nil {
			t.Errorf("%s: err = %v, want nil", name, err)
		}
	}

	mut := func(n int, f func(*agentrun.ProposedSubtaskInput)) []agentrun.ProposedSubtaskInput {
		in := subtaskInputs(n)
		f(&in[n-1])
		return in
	}
	uid := "<@user:018f0000-0000-7000-8000-000000000000>"
	bad := map[string][]agentrun.ProposedSubtaskInput{
		"zero":           nil,
		"one":            subtaskInputs(1),
		"eleven":         subtaskInputs(11),
		"empty title":    mut(2, func(i *agentrun.ProposedSubtaskInput) { i.Title = " " }),
		"201 title":      mut(2, func(i *agentrun.ProposedSubtaskInput) { i.Title = strings.Repeat("あ", 201) }),
		"newline title":  mut(2, func(i *agentrun.ProposedSubtaskInput) { i.Title = "a\nb" }),
		"blank body":     mut(2, func(i *agentrun.ProposedSubtaskInput) { i.Body = " \n " }),
		"10001 body":     mut(2, func(i *agentrun.ProposedSubtaskInput) { i.Body = strings.Repeat("あ", 10001) }),
		"mention title":  mut(2, func(i *agentrun.ProposedSubtaskInput) { i.Title = "a " + uid }),
		"mention body":   mut(2, func(i *agentrun.ProposedSubtaskInput) { i.Body = uid }),
		"after zero":     mut(2, func(i *agentrun.ProposedSubtaskInput) { i.After = []int{0} }),
		"after self":     mut(2, func(i *agentrun.ProposedSubtaskInput) { i.After = []int{2} }),
		"after later":    mut(2, func(i *agentrun.ProposedSubtaskInput) { i.After = []int{3} }),
		"after in first": mut(3, func(i *agentrun.ProposedSubtaskInput) { i.After = []int{1, 1} }),
	}
	for name, in := range bad {
		if _, err := agentrun.NewProposedSubtasks(in); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: err = %v, want ErrValidation", name, err)
		}
	}
	// 何番目かが文に入る。
	_, err = agentrun.NewProposedSubtasks(bad["blank body"])
	if err == nil || !strings.Contains(err.Error(), "2 番目") {
		t.Errorf("err = %v, want 2 番目", err)
	}
}

func TestRun_ActorFor(t *testing.T) {
	r := agentrun.Run{AgentID: agent.NewID(), Requester: user.NewID()}
	other := user.NewID()
	a, err := r.ActorFor(other)
	if err != nil || !a.Principal.Kind.IsAgent() || a.OnBehalfOf != other.Principal() {
		t.Errorf("ActorFor = %+v, %v", a, err)
	}
	if def, err := r.Actor(); err != nil || def.OnBehalfOf != r.Requester.Principal() {
		t.Errorf("Actor = %+v, %v", def, err)
	}
}
