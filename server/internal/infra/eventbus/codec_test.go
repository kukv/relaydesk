package eventbus

import (
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

func TestCodec_RoundTrip(t *testing.T) {
	ws := workspace.ID(uuid.New())
	p := project.ID(uuid.New())
	tk := task.ID(uuid.New())
	cases := []app.Event{
		app.TaskChanged{WorkspaceID: ws, ProjectID: p, TaskID: tk},
		app.TaskRemoved{WorkspaceID: ws, ProjectID: p, TaskID: tk},
		app.ProjectChanged{WorkspaceID: ws, ProjectID: p},
		app.CommentChanged{WorkspaceID: ws, ProjectID: p, TaskID: tk, CommentID: comment.NewID()},
		app.AgentRunChanged{WorkspaceID: ws, ProjectID: p, TaskID: tk, RunID: agentrun.NewID()},
		app.MembershipRevoked{WorkspaceID: ws, Principal: principal.Principal{Kind: principal.KindAgent, ID: uuid.New()}},
		app.NotificationChanged{WorkspaceID: ws, Recipient: user.NewID()},
	}
	for _, want := range cases {
		b, err := encode(want)
		if err != nil {
			t.Fatalf("encode(%#v): %v", want, err)
		}
		got, err := decode(b)
		if err != nil {
			t.Fatalf("decode(%s): %v", b, err)
		}
		if got != want {
			t.Errorf("往復で変わった: got %#v, want %#v", got, want)
		}
	}
}

func TestDecode_UnknownType(t *testing.T) {
	b := []byte(`{"type":"foo.bar","workspace":"` + uuid.NewString() + `"}`)
	if _, err := decode(b); err == nil {
		t.Fatal("未知の type でエラーにならない")
	}
}

func TestDecode_Broken(t *testing.T) {
	ws := uuid.NewString()
	for _, b := range []string{
		`{`,
		`{"type":"project.changed","workspace":"not-a-uuid","project":"` + uuid.NewString() + `"}`,
		`{"type":"task.changed","workspace":"` + ws + `","project":"` + uuid.NewString() + `"}`,
		`{"type":"project.changed","workspace":"` + ws + `"}`,
		`{"type":"comment.changed","workspace":"` + ws + `","project":"` + uuid.NewString() + `","task":"` + uuid.NewString() + `"}`,
		`{"type":"agent_run_changed","workspace":"` + ws + `","project":"` + uuid.NewString() + `","task":"` + uuid.NewString() + `"}`,
		`{"type":"membership.revoked","workspace":"` + ws + `","principalKind":"robot","principalId":"` + uuid.NewString() + `"}`,
		`{"type":"membership.revoked","workspace":"` + ws + `","principalKind":"user"}`,
		`{"type":"notification.changed","workspace":"` + ws + `"}`,
	} {
		if _, err := decode([]byte(b)); err == nil {
			t.Errorf("壊れた入力 %q でエラーにならない", b)
		}
	}
}

type unknownEvent struct{}

func (unknownEvent) Workspace() workspace.ID { return workspace.ID{} }

func TestEncode_UnknownEvent(t *testing.T) {
	if _, err := encode(unknownEvent{}); err == nil {
		t.Fatal("未知のイベントでエラーにならない")
	}
}
