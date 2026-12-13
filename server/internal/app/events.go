package app

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Event は画面に取り直しを促すイベント。「何が変わったか」の ID だけを運び、本文や名前は入れない。
// 種類を足すときは infra/eventbus/codec.go の encode・decode、realtime.Service.Decide、http の eventFrame にも足す。
type Event interface {
	// Workspace はイベントが起きたワークスペース。そのワークスペースの購読にだけ配る。
	Workspace() workspace.ID
}

// TaskChanged はタスクが作られた・変わったことを表す。
type TaskChanged struct {
	WorkspaceID workspace.ID
	ProjectID   project.ID
	TaskID      task.ID
}

// TaskRemoved はタスクがプロジェクトから無くなったことを表す(削除と、移動の移し元)。
type TaskRemoved struct {
	WorkspaceID workspace.ID
	ProjectID   project.ID
	TaskID      task.ID
}

// ProjectChanged はプロジェクトが作られた・変わったことを表す。
type ProjectChanged struct {
	WorkspaceID workspace.ID
	ProjectID   project.ID
}

// CommentChanged はタスクのコメントが書かれた・編集された・削除されたことを表す。
type CommentChanged struct {
	WorkspaceID workspace.ID
	ProjectID   project.ID
	TaskID      task.ID
	CommentID   comment.ID
}

// AgentRunChanged はタスクのエージェントの run が立った・依頼が足された・状態が変わったことを表す。
type AgentRunChanged struct {
	WorkspaceID workspace.ID
	ProjectID   project.ID
	TaskID      task.ID
	RunID       agentrun.ID
}

// MembershipRevoked は Principal がワークスペースから外れたことを表す。本人の購読にだけ届け、届けたら閉じる。
type MembershipRevoked struct {
	WorkspaceID workspace.ID
	Principal   principal.Principal
}

// NotificationChanged は Recipient の受信箱の通知が増えた・変わったことを表す。Broker が本人の購読にだけ届ける
// (閉じない)。
type NotificationChanged struct {
	WorkspaceID workspace.ID
	Recipient   user.ID
}

func (e TaskChanged) Workspace() workspace.ID         { return e.WorkspaceID }
func (e TaskRemoved) Workspace() workspace.ID         { return e.WorkspaceID }
func (e ProjectChanged) Workspace() workspace.ID      { return e.WorkspaceID }
func (e CommentChanged) Workspace() workspace.ID      { return e.WorkspaceID }
func (e AgentRunChanged) Workspace() workspace.ID     { return e.WorkspaceID }
func (e MembershipRevoked) Workspace() workspace.ID   { return e.WorkspaceID }
func (e NotificationChanged) Workspace() workspace.ID { return e.WorkspaceID }

// Publisher はイベントを配る。実装はコミットの後に送り(AfterCommit)、ブロックしない。
// 送れなかったらログに残すだけで、呼び出し元には返さない(変更そのものは成功しているため)。
type Publisher interface {
	Publish(ctx context.Context, e Event)
}
