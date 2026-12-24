package realtime_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/app/realtime"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// fakeScopes は members に入っている人だけをワークスペースのメンバーとし、visible に入っているプロジェクトだけを
// 見られるとする。
type fakeScopes struct {
	members map[user.ID]bool
	visible map[project.ID]bool
}

func (f fakeScopes) Scope(_ context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error) {
	if !f.members[actor] {
		return access.WorkspaceScope{}, fmt.Errorf("%w: workspace", domain.ErrNotFound)
	}
	return access.GrantWorkspace(uuid.UUID(ws), actor.Principal(), access.RoleMember), nil
}

func (f fakeScopes) ProjectScope(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, error) {
	scope, err := f.Scope(ctx, actor, ws)
	if err != nil {
		return access.ProjectScope{}, err
	}
	if !f.visible[id] {
		return access.ProjectScope{}, fmt.Errorf("%w: project", domain.ErrNotFound)
	}
	return access.GrantProject(scope, uuid.UUID(id), access.ProjectRoleParticipant), nil
}

func TestDecide(t *testing.T) {
	ws := wsID()
	member, removed := user.NewID(), user.NewID()
	seen, hidden := project.NewID(), project.NewID()
	f := fakeScopes{members: map[user.ID]bool{member: true}, visible: map[project.ID]bool{seen: true}}
	svc := realtime.NewService(realtime.NewBroker(), f, f)

	tests := []struct {
		name  string
		actor user.ID
		e     app.Event
		want  realtime.Decision
	}{
		{"見えるプロジェクトのタスク", member, app.TaskChanged{WorkspaceID: ws, ProjectID: seen, TaskID: task.NewID()}, realtime.Deliver},
		{"見えるプロジェクトから消えたタスク", member, app.TaskRemoved{WorkspaceID: ws, ProjectID: seen, TaskID: task.NewID()}, realtime.Deliver},
		{"見えるプロジェクト", member, app.ProjectChanged{WorkspaceID: ws, ProjectID: seen}, realtime.Deliver},
		{"見えるプロジェクトのコメント", member, app.CommentChanged{WorkspaceID: ws, ProjectID: seen, TaskID: task.NewID(), CommentID: comment.NewID()}, realtime.Deliver},
		{"見えないプロジェクトのコメント", member, app.CommentChanged{WorkspaceID: ws, ProjectID: hidden, TaskID: task.NewID(), CommentID: comment.NewID()}, realtime.Skip},
		{"見えるプロジェクトの run", member, app.AgentRunChanged{WorkspaceID: ws, ProjectID: seen, TaskID: task.NewID(), RunID: agentrun.NewID()}, realtime.Deliver},
		{"見えないプロジェクトの run", member, app.AgentRunChanged{WorkspaceID: ws, ProjectID: hidden, TaskID: task.NewID(), RunID: agentrun.NewID()}, realtime.Skip},
		{"見えないプロジェクトのタスク", member, app.TaskChanged{WorkspaceID: ws, ProjectID: hidden, TaskID: task.NewID()}, realtime.Skip},
		{"見えないプロジェクト", member, app.ProjectChanged{WorkspaceID: ws, ProjectID: hidden}, realtime.Skip},
		{"メンバーでなくなっていた", removed, app.TaskChanged{WorkspaceID: ws, ProjectID: seen, TaskID: task.NewID()}, realtime.Close},
		{"本人が外された", member, app.MembershipRevoked{WorkspaceID: ws, Principal: member.Principal()}, realtime.DeliverAndClose},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := svc.Decide(context.Background(), tt.actor, tt.e)
			if err != nil {
				t.Fatal(err)
			}
			if got.Writes() != tt.want.Writes() || got.Closes() != tt.want.Closes() {
				t.Errorf("Decide = (writes %v, closes %v), want (writes %v, closes %v)",
					got.Writes(), got.Closes(), tt.want.Writes(), tt.want.Closes())
			}
		})
	}
}

// 非メンバーには購読を残さず ErrNotFound を返す。
func TestOpen_NonMemberIsNotFound(t *testing.T) {
	member, outsider := user.NewID(), user.NewID()
	f := fakeScopes{members: map[user.ID]bool{member: true}}
	svc := realtime.NewService(realtime.NewBroker(), f, f)
	ws := wsID()

	if _, err := svc.Open(context.Background(), outsider, ws); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("Open(outsider) err = %v, want ErrNotFound", err)
	}
	sub, err := svc.Open(context.Background(), member, ws)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if closed(sub) || sub.Principal() != member.Principal() || sub.WorkspaceID() != ws {
		t.Fatalf("member subscription: closed %v, principal %v, ws %v", closed(sub), sub.Principal(), sub.WorkspaceID())
	}
}

// 通知の変更は宛先の本人にだけ書く(Broker が宛先にだけ届けるが、念のため)。
func TestDecide_NotificationOnlyForRecipient(t *testing.T) {
	ws := wsID()
	me, other := user.NewID(), user.NewID()
	f := fakeScopes{members: map[user.ID]bool{me: true, other: true}}
	svc := realtime.NewService(realtime.NewBroker(), f, f)
	e := app.NotificationChanged{WorkspaceID: ws, Recipient: me}

	if d, err := svc.Decide(context.Background(), me, e); err != nil || !d.Writes() || d.Closes() {
		t.Errorf("recipient: %v, %v, want Deliver", d, err)
	}
	if d, err := svc.Decide(context.Background(), other, e); err != nil || d.Writes() || d.Closes() {
		t.Errorf("other: %v, %v, want Skip", d, err)
	}
}

// 購読の上限を超えたら ErrTooManySubscriptions。非メンバーの購読は残らないので、上限の枠を使わない。
func TestOpen_TooManySubscriptions(t *testing.T) {
	member, outsider := user.NewID(), user.NewID()
	f := fakeScopes{members: map[user.ID]bool{member: true}}
	svc := realtime.NewService(realtime.NewBroker(realtime.WithLimits(1, 100)), f, f)
	ws := wsID()
	ctx := context.Background()

	for range 3 {
		if _, err := svc.Open(ctx, outsider, ws); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("Open(outsider) err = %v, want ErrNotFound", err)
		}
	}
	sub, err := svc.Open(ctx, member, ws)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Open(ctx, member, ws); !errors.Is(err, realtime.ErrTooManySubscriptions) {
		t.Fatalf("Open(member) err = %v, want ErrTooManySubscriptions", err)
	}
	sub.Close()
	sub, err = svc.Open(ctx, member, ws)
	if err != nil {
		t.Fatalf("閉じた後に開けない: %v", err)
	}
	sub.Close()
}
