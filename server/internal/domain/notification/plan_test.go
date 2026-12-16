package notification_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/notification"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

func uid(b byte) user.ID {
	var u uuid.UUID
	u[15] = b
	return user.ID(u)
}

func all(user.ID) bool { return true }

func TestPlan_ExcludesActor(t *testing.T) {
	me, other := uid(1), uid(2)
	got := notification.Plan(activity.ByPrincipal(me.Principal()), []notification.Reason{
		{Kind: notification.KindCommented, To: me},
		{Kind: notification.KindTeamMentioned, To: me},
		{Kind: notification.KindCommented, To: other},
	}, all)
	if len(got) != 1 || got[0].To != other {
		t.Fatalf("got = %v, want only other", got)
	}
}

func TestPlan_KeepsSelfMention(t *testing.T) {
	me := uid(1)
	got := notification.Plan(activity.ByPrincipal(me.Principal()), []notification.Reason{
		{Kind: notification.KindCommented, To: me},
		{Kind: notification.KindMentioned, To: me},
	}, all)
	if len(got) != 1 || got[0].To != me || !got[0].Kind.IsMentioned() {
		t.Fatalf("got = %v, want one mentioned for me", got)
	}
}

func TestPlan_AgentActorDoesNotMatchUser(t *testing.T) {
	u := uid(1)
	agent := principal.Principal{Kind: principal.KindAgent, ID: uuid.UUID(u)}
	got := notification.Plan(activity.ByPrincipal(agent), []notification.Reason{{Kind: notification.KindAssigned, To: u}}, all)
	if len(got) != 1 {
		t.Fatalf("got = %v, want 1", got)
	}
}

func TestPlan_ExcludesThoseWhoCannotReceive(t *testing.T) {
	a, b := uid(1), uid(2)
	got := notification.Plan(activity.ByPrincipal(uid(9).Principal()), []notification.Reason{
		{Kind: notification.KindAssigned, To: a},
		{Kind: notification.KindAssigned, To: b},
	}, func(id user.ID) bool { return id == b })
	if len(got) != 1 || got[0].To != b {
		t.Fatalf("got = %v, want only b", got)
	}
}

func TestPlan_KeepsHighestPriorityPerRecipient(t *testing.T) {
	a, b := uid(1), uid(2)
	got := notification.Plan(activity.ByPrincipal(uid(9).Principal()), []notification.Reason{
		{Kind: notification.KindCommented, To: a},
		{Kind: notification.KindMentioned, To: a},
		{Kind: notification.KindAssigned, To: b},
		{Kind: notification.KindTeamMentioned, To: b},
		{Kind: notification.KindStatusChanged, To: b},
	}, all)
	if len(got) != 2 {
		t.Fatalf("got = %v, want 2", got)
	}
	if got[0].To != a || !got[0].Kind.IsMentioned() {
		t.Errorf("a = %v, want mentioned", got[0])
	}
	if got[1].To != b || !got[1].Kind.IsTeamMentioned() {
		t.Errorf("b = %v, want team_mentioned", got[1])
	}
}

func TestPlan_PriorityOrder(t *testing.T) {
	a := uid(1)
	order := []notification.Kind{
		notification.KindAgentQuestion, notification.KindMentioned, notification.KindTeamMentioned, notification.KindAssigned,
		notification.KindCommented, notification.KindStatusChanged,
	}
	for i := 0; i < len(order)-1; i++ {
		got := notification.Plan(activity.ByPrincipal(uid(9).Principal()), []notification.Reason{
			{Kind: order[i+1], To: a}, {Kind: order[i], To: a},
		}, all)
		if got[0].Kind != order[i] {
			t.Errorf("%s vs %s: got %s", order[i], order[i+1], got[0].Kind)
		}
	}
}

func TestPlan_OrderedByRecipientID(t *testing.T) {
	got := notification.Plan(activity.ByPrincipal(uid(9).Principal()), []notification.Reason{
		{Kind: notification.KindAssigned, To: uid(3)},
		{Kind: notification.KindAssigned, To: uid(1)},
		{Kind: notification.KindAssigned, To: uid(2)},
	}, all)
	if got[0].To != uid(1) || got[1].To != uid(2) || got[2].To != uid(3) {
		t.Fatalf("got = %v", got)
	}
}

func TestPlan_EmptyIsEmptySlice(t *testing.T) {
	me := uid(1)
	got := notification.Plan(activity.ByPrincipal(me.Principal()), []notification.Reason{{Kind: notification.KindCommented, To: me}}, all)
	if got == nil || len(got) != 0 {
		t.Fatalf("got = %#v, want non-nil empty", got)
	}
}

// ルールの変更は、行為者本人の除外が効かない(担当者本人にも届く)。人の変更なら本人には届かない。
func TestPlan_RuleActorExcludesNobody(t *testing.T) {
	me := uid(1)
	reasons := []notification.Reason{{Kind: notification.KindAssigned, To: me}}
	if got := notification.Plan(activity.ByRule(uuid.New()), reasons, all); len(got) != 1 || got[0].To != me {
		t.Errorf("rule: got = %v, want me", got)
	}
	if got := notification.Plan(activity.ByPrincipal(me.Principal()), reasons, all); len(got) != 0 {
		t.Errorf("user: got = %v, want none", got)
	}
}
