package eventbus

import (
	"encoding/json"
	"fmt"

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

// メッセージ上のイベントの種類。SSE のイベント名と揃える。
const (
	typeTaskChanged         = "task.changed"
	typeTaskRemoved         = "task.removed"
	typeProjectChanged      = "project.changed"
	typeCommentChanged      = "comment.changed"
	typeAgentRunChanged     = "agent_run.changed"
	typeMembershipRevoked   = "membership.revoked"
	typeNotificationChanged = "notification.changed"
)

// wireEvent はメッセージ基盤で運ぶイベントの JSON の形。
type wireEvent struct {
	Type          string     `json:"type"`
	Workspace     uuid.UUID  `json:"workspace"`
	Project       *uuid.UUID `json:"project,omitempty"`
	Task          *uuid.UUID `json:"task,omitempty"`
	Comment       *uuid.UUID `json:"comment,omitempty"`
	Run           *uuid.UUID `json:"run,omitempty"`
	PrincipalKind string     `json:"principalKind,omitempty"`
	PrincipalID   *uuid.UUID `json:"principalId,omitempty"`
	Recipient     *uuid.UUID `json:"recipient,omitempty"`
}

// encode はイベントを JSON にする。
func encode(e app.Event) ([]byte, error) {
	w := wireEvent{Workspace: uuid.UUID(e.Workspace())}
	// 種類を足すときは decode、realtime.Service.Decide、http の eventFrame にも足す。
	switch e := e.(type) {
	case app.TaskChanged:
		p, t := uuid.UUID(e.ProjectID), uuid.UUID(e.TaskID)
		w.Type, w.Project, w.Task = typeTaskChanged, &p, &t
	case app.TaskRemoved:
		p, t := uuid.UUID(e.ProjectID), uuid.UUID(e.TaskID)
		w.Type, w.Project, w.Task = typeTaskRemoved, &p, &t
	case app.ProjectChanged:
		p := uuid.UUID(e.ProjectID)
		w.Type, w.Project = typeProjectChanged, &p
	case app.CommentChanged:
		p, t, c := uuid.UUID(e.ProjectID), uuid.UUID(e.TaskID), uuid.UUID(e.CommentID)
		w.Type, w.Project, w.Task, w.Comment = typeCommentChanged, &p, &t, &c
	case app.AgentRunChanged:
		p, t, r := uuid.UUID(e.ProjectID), uuid.UUID(e.TaskID), uuid.UUID(e.RunID)
		w.Type, w.Project, w.Task, w.Run = typeAgentRunChanged, &p, &t, &r
	case app.MembershipRevoked:
		id := e.Principal.ID
		w.Type, w.PrincipalKind, w.PrincipalID = typeMembershipRevoked, string(e.Principal.Kind), &id
	case app.NotificationChanged:
		r := uuid.UUID(e.Recipient)
		w.Type, w.Recipient = typeNotificationChanged, &r
	default:
		return nil, fmt.Errorf("unknown event %T", e)
	}
	return json.Marshal(w)
}

// decode は JSON をイベントに戻す。
func decode(b []byte) (app.Event, error) {
	var w wireEvent
	if err := json.Unmarshal(b, &w); err != nil {
		return nil, fmt.Errorf("decode event: %w", err)
	}
	ws := workspace.ID(w.Workspace)
	// 種類を足すときは encode、realtime.Service.Decide、http の eventFrame にも足す。
	switch w.Type {
	case typeTaskChanged, typeTaskRemoved:
		if w.Project == nil || w.Task == nil {
			return nil, fmt.Errorf("decode event: %s without project or task", w.Type)
		}
		p, t := project.ID(*w.Project), task.ID(*w.Task)
		if w.Type == typeTaskChanged {
			return app.TaskChanged{WorkspaceID: ws, ProjectID: p, TaskID: t}, nil
		}
		return app.TaskRemoved{WorkspaceID: ws, ProjectID: p, TaskID: t}, nil
	case typeProjectChanged:
		if w.Project == nil {
			return nil, fmt.Errorf("decode event: %s without project", w.Type)
		}
		return app.ProjectChanged{WorkspaceID: ws, ProjectID: project.ID(*w.Project)}, nil
	case typeCommentChanged:
		if w.Project == nil || w.Task == nil || w.Comment == nil {
			return nil, fmt.Errorf("decode event: %s without project, task or comment", w.Type)
		}
		return app.CommentChanged{WorkspaceID: ws, ProjectID: project.ID(*w.Project), TaskID: task.ID(*w.Task), CommentID: comment.ID(*w.Comment)}, nil
	case typeAgentRunChanged:
		if w.Project == nil || w.Task == nil || w.Run == nil {
			return nil, fmt.Errorf("decode event: %s without project, task or run", w.Type)
		}
		return app.AgentRunChanged{WorkspaceID: ws, ProjectID: project.ID(*w.Project), TaskID: task.ID(*w.Task), RunID: agentrun.ID(*w.Run)}, nil
	case typeMembershipRevoked:
		if w.PrincipalID == nil {
			return nil, fmt.Errorf("decode event: %s without principal", w.Type)
		}
		kind, err := principal.ParseKind(w.PrincipalKind)
		if err != nil {
			return nil, fmt.Errorf("decode event: %w", err)
		}
		return app.MembershipRevoked{WorkspaceID: ws, Principal: principal.Principal{Kind: kind, ID: *w.PrincipalID}}, nil
	case typeNotificationChanged:
		if w.Recipient == nil {
			return nil, fmt.Errorf("decode event: %s without recipient", w.Type)
		}
		return app.NotificationChanged{WorkspaceID: ws, Recipient: user.ID(*w.Recipient)}, nil
	}
	return nil, fmt.Errorf("decode event: unknown type %q", w.Type)
}
