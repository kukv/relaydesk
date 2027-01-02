package appworkspace

import (
	"context"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Repository はワークスペースとメンバーの永続化。不在は domain.ErrNotFound、一意制約違反は domain.ErrConflict を返す。
// メンバーの表示名は読み出し時に埋める(保存はしない)。
type Repository interface {
	Create(ctx context.Context, ws workspace.Workspace) error
	// FindForUpdate はトランザクションの中でワークスペースの行を FOR UPDATE で読み、その後でメンバーを読む。
	FindForUpdate(ctx context.Context, scope access.WorkspaceScope) (workspace.Workspace, error)
	Find(ctx context.Context, scope access.WorkspaceScope) (workspace.Workspace, error)
	// Save は名前・説明を上書きし、メンバーを ws.Members と同じにする。ワークスペースが無ければ ErrNotFound。
	Save(ctx context.Context, ws workspace.Workspace) error
	// ListByPrincipal は p がメンバーであるワークスペースを返す。無ければ空のスライス。
	ListByPrincipal(ctx context.Context, p principal.Principal) ([]workspace.Workspace, error)
	// FindMembership は p のロールを返す。メンバーでない、またはワークスペースが無ければ ErrNotFound(区別しない)。
	FindMembership(ctx context.Context, ws workspace.ID, p principal.Principal) (access.WorkspaceRole, error)
	// LockWorkspaceShared はトランザクションの中でワークスペースの行を FOR SHARE で読む。無ければ ErrNotFound。
	LockWorkspaceShared(ctx context.Context, ws workspace.ID) error
	// AddMember はメンバーを 1 人足す。すでにメンバーなら何もしない(ロールも変えない)。ワークスペースの行は押さえない。
	// Service.EnsureServiceAccount だけが、ワークスペースを LockWorkspaceShared で押さえた同じトランザクションの中で呼ぶ
	// (メンバーの全体を書き直す Save は FOR UPDATE が要り、FOR SHARE を持つ呼び出し元からは使えないため)。
	AddMember(ctx context.Context, ws workspace.ID, m workspace.Member) error
	// FindByIDForUpdate はスコープを持たずに行を FOR UPDATE で読む。招待の承認だけが使う。
	// 承認する人はまだメンバーではなく Scope を作れないため、これがスコープを通らない唯一の読み取りになる。
	FindByIDForUpdate(ctx context.Context, id workspace.ID) (workspace.Workspace, error)

	// CreateServiceAccount は手で作ったサービスアカウントの説明を保存する。利用者とメンバーの行は書かない。
	CreateServiceAccount(ctx context.Context, a workspace.ServiceAccount) error
	// SaveServiceAccount は説明と削除日時を上書きする(名前は利用者の側に保存する)。無ければ ErrNotFound。
	SaveServiceAccount(ctx context.Context, a workspace.ServiceAccount) error
	// FindServiceAccount は今いるサービスアカウントを返す。削除済み・別のワークスペースのもの・自動化は ErrNotFound。
	FindServiceAccount(ctx context.Context, scope access.WorkspaceScope, id user.ID) (workspace.ServiceAccount, error)
	// ListServiceAccounts は削除済みも含めて作成順に返す。自動化は含まない。無ければ空のスライス。
	ListServiceAccounts(ctx context.Context, scope access.WorkspaceScope) ([]workspace.ServiceAccount, error)

	// CreateInvitation は招待を保存する。同じワークスペース・同じメールアドレス宛ての未処理の招待がすでにあれば ErrConflict。
	CreateInvitation(ctx context.Context, inv workspace.Invitation) error
	// SaveInvitation は招待の状態と期限を上書きする。招待が無ければ ErrNotFound。
	SaveInvitation(ctx context.Context, inv workspace.Invitation) error
	// FindInvitationForUpdate は scope のワークスペースの招待を FOR UPDATE で読む。管理者の再送・取り消し用。
	// 別のワークスペースの招待は ErrNotFound(存在を区別しない)。
	FindInvitationForUpdate(ctx context.Context, scope access.WorkspaceScope, id workspace.InvitationID) (workspace.Invitation, error)
	// FindInvitationForInviteeForUpdate はスコープを持たずに招待を FOR UPDATE で読む。本人の承認・辞退だけが使う。
	// 招待された人はまだメンバーではなく Scope を作れないため、スコープの代わりに、読んだ招待のメールアドレスと
	// 本人の確認済みのメールアドレスの突き合わせ(Invitation.Accept / Decline)で守る。
	FindInvitationForInviteeForUpdate(ctx context.Context, id workspace.InvitationID) (workspace.Invitation, error)
	// ListInvitations は scope のワークスペースの招待を、状態を問わず作成順に返す。無ければ空のスライス。
	ListInvitations(ctx context.Context, scope access.WorkspaceScope) ([]workspace.Invitation, error)
	// HasPendingInvitation は ws に email 宛ての未処理(期限切れを含む)の招待があるかを返す。
	HasPendingInvitation(ctx context.Context, ws workspace.ID, email user.Email) (bool, error)
	// ListPendingInvitationsFor は email 宛ての未処理(期限切れを含む)の招待を、ワークスペース名とともに作成順に返す。
	ListPendingInvitationsFor(ctx context.Context, email user.Email) ([]InvitationWithWorkspace, error)
}

// InvitationWithWorkspace は本人向けの招待の一覧の 1 件。招待された人はまだメンバーではないため、
// ワークスペースは名前だけを持つ。
type InvitationWithWorkspace struct {
	Invitation    workspace.Invitation
	WorkspaceName workspace.Name
}

// WorkspaceCreatedHook はワークスペースを作ったときに呼ばれる。作る操作と同じトランザクションの中で呼び、
// エラーを返すと作る操作ごとロールバックする(既定のステータスを入れる、など)。
type WorkspaceCreatedHook interface {
	WorkspaceCreated(ctx context.Context, ws workspace.ID) error
}

// MemberRemovedHook はメンバーがワークスペースから外れたときに呼ばれる。外す操作と同じトランザクションの中で呼び、
// エラーを返すと外す操作ごとロールバックする(チームからも外す、など)。
type MemberRemovedHook interface {
	MemberRemoved(ctx context.Context, ws workspace.ID, who principal.Principal) error
}
