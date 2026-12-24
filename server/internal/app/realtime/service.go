package realtime

import (
	"context"
	"errors"
	"fmt"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Scoper はワークスペースのスコープを作る(appworkspace.Service が満たす)。メンバーでなければ ErrNotFound。
type Scoper interface {
	Scope(ctx context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error)
}

// ProjectScoper はプロジェクトのスコープを作る(appproject.Service が満たす)。メンバーでない・プロジェクトが無い・
// 見られないのいずれも ErrNotFound。
type ProjectScoper interface {
	ProjectScope(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, error)
}

// Decision は 1 つのイベントを 1 つの接続にどう扱うか。
type Decision int

const (
	// Deliver は書いて接続を続ける。
	Deliver Decision = iota + 1
	// Skip は書かずに接続を続ける(見られないプロジェクトのイベント)。
	Skip
	// DeliverAndClose は書いてから接続を閉じる(本人がワークスペースから外された)。
	DeliverAndClose
	// Close は書かずに接続を閉じる(いつの間にかワークスペースのメンバーでなくなっていた)。
	Close
)

// Writes はイベントを接続に書くか。
func (d Decision) Writes() bool { return d == Deliver || d == DeliverAndClose }

// Closes は接続を閉じるか。
func (d Decision) Closes() bool { return d == DeliverAndClose || d == Close }

// Service は SSE の購読を開き、イベントを接続ごとに見られるかで振り分ける。
type Service struct {
	broker   *Broker
	scopes   Scoper
	projects ProjectScoper
}

func NewService(broker *Broker, scopes Scoper, projects ProjectScoper) *Service {
	return &Service{broker: broker, scopes: scopes, projects: projects}
}

// Open はワークスペース ws の購読を開く。メンバーでなければ購読を閉じて ErrNotFound。購読の上限を超えていれば
// ErrTooManySubscriptions。
// 先に購読してから所属を確かめる。間で外された場合の MembershipRevoked を取りこぼさないため。
func (s *Service) Open(ctx context.Context, actor user.ID, ws workspace.ID) (*Subscription, error) {
	sub, err := s.broker.Subscribe(ws, actor.Principal())
	if err != nil {
		return nil, err
	}
	if _, err := s.scopes.Scope(ctx, actor, ws); err != nil {
		sub.Close()
		return nil, err
	}
	return sub, nil
}

// Decide はイベント e を actor の接続にどう扱うかを決める。プロジェクトの中のイベントは、そのプロジェクトを
// 今見られるときだけ書く。見られなければ所属を確かめ直し、メンバーでなくなっていたら接続を閉じる。
func (s *Service) Decide(ctx context.Context, actor user.ID, e app.Event) (Decision, error) {
	// 種類を足すときは infra/eventbus/codec.go と http の eventFrame にも足す。
	switch e := e.(type) {
	case app.TaskChanged:
		return s.decideInProject(ctx, actor, e.WorkspaceID, e.ProjectID)
	case app.TaskRemoved:
		return s.decideInProject(ctx, actor, e.WorkspaceID, e.ProjectID)
	case app.ProjectChanged:
		return s.decideInProject(ctx, actor, e.WorkspaceID, e.ProjectID)
	case app.CommentChanged:
		return s.decideInProject(ctx, actor, e.WorkspaceID, e.ProjectID)
	case app.AgentRunChanged:
		return s.decideInProject(ctx, actor, e.WorkspaceID, e.ProjectID)
	case app.MembershipRevoked:
		// Broker が本人の購読にだけ届けるので、ここに来たのは本人。
		return DeliverAndClose, nil
	case app.NotificationChanged:
		// Broker が宛先の購読にだけ届けるが、念のため本人以外には書かない。
		if e.Recipient != actor {
			return Skip, nil
		}
		return Deliver, nil
	}
	return 0, fmt.Errorf("unknown event %T", e)
}

func (s *Service) decideInProject(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (Decision, error) {
	ps, err := s.projects.ProjectScope(ctx, actor, ws, id)
	if err == nil {
		if ps.Require(access.PermProjectRead) != nil {
			return Skip, nil
		}
		return Deliver, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return 0, err
	}
	// 見られないのか、メンバーでなくなったのかを分ける。
	if _, err := s.scopes.Scope(ctx, actor, ws); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return Close, nil
		}
		return 0, err
	}
	return Skip, nil
}
