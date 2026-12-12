package activity_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
)

func TestByPrincipal(t *testing.T) {
	u := principal.Principal{Kind: principal.KindUser, ID: uuid.New()}
	if a := activity.ByPrincipal(u); !a.Kind.IsUser() || a.Principal != u {
		t.Errorf("ByPrincipal(user) = %+v", a)
	}
	ag := principal.Principal{Kind: principal.KindAgent, ID: uuid.New()}
	if a := activity.ByPrincipal(ag); !a.Kind.IsAgent() || a.Principal != ag {
		t.Errorf("ByPrincipal(agent) = %+v", a)
	}
}

func TestByAgent_RequiresRequester(t *testing.T) {
	ag := principal.Principal{Kind: principal.KindAgent, ID: uuid.New()}
	if _, err := activity.ByAgent(ag, principal.Principal{}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("err = %v, want ErrValidation", err)
	}
	req := principal.Principal{Kind: principal.KindUser, ID: uuid.New()}
	a, err := activity.ByAgent(ag, req)
	if err != nil {
		t.Fatal(err)
	}
	if !a.Kind.IsAgent() || a.Principal != ag || a.OnBehalfOf != req {
		t.Errorf("ByAgent = %+v", a)
	}
	if _, err := activity.ByAgent(req, req); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("ByAgent(user, _) err = %v, want ErrValidation", err)
	}
}

func TestParseField(t *testing.T) {
	id := uuid.New()
	for _, raw := range []string{"title", "body", "status", "start_date", "due_date", "labels", "assignees", "milestone", "parent", "project", "number", "property:" + id.String()} {
		if _, err := activity.ParseField(raw); err != nil {
			t.Errorf("ParseField(%q) error: %v", raw, err)
		}
	}
	if got := activity.PropertyField(id); string(got) != "property:"+id.String() {
		t.Errorf("PropertyField = %q", got)
	}
	for _, raw := range []string{"", "name", "property:", "property:x"} {
		if _, err := activity.ParseField(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("ParseField(%q) err = %v, want ErrValidation", raw, err)
		}
	}
}

func TestParseEntryKind(t *testing.T) {
	for raw, pred := range map[string]func(activity.EntryKind) bool{
		"created":               activity.EntryKind.IsCreated,
		"updated":               activity.EntryKind.IsUpdated,
		"moved":                 activity.EntryKind.IsMoved,
		"relation_added":        activity.EntryKind.IsRelationAdded,
		"relation_removed":      activity.EntryKind.IsRelationRemoved,
		"pull_request_linked":   activity.EntryKind.IsPullRequestLinked,
		"pull_request_unlinked": activity.EntryKind.IsPullRequestUnlinked,
	} {
		k, err := activity.ParseEntryKind(raw)
		if err != nil {
			t.Errorf("ParseEntryKind(%q) error: %v", raw, err)
			continue
		}
		if !pred(k) {
			t.Errorf("predicate for %q is false", raw)
		}
	}
	if activity.EntryPullRequestLinked.IsPullRequestUnlinked() || activity.EntryPullRequestUnlinked.IsPullRequestLinked() {
		t.Error("pull request predicates overlap")
	}
	if _, err := activity.ParseEntryKind("linked"); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("ParseEntryKind(linked) err = %v, want ErrValidation", err)
	}
}
