// Package workspacetest はワークスペースのユースケースのテストで使うインメモリのフェイクを提供する。
package workspacetest

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/kukv/relaydesk/server/internal/app"
	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Workspaces は appworkspace.Repository のインメモリ実装。作成順に並べて返す。
type Workspaces struct {
	byID     map[workspace.ID]workspace.Workspace
	order    []workspace.ID
	invs     map[workspace.InvitationID]workspace.Invitation
	invOrder []workspace.InvitationID
	accounts []workspace.ServiceAccount
}

func NewWorkspaces() *Workspaces {
	return &Workspaces{byID: map[workspace.ID]workspace.Workspace{}, invs: map[workspace.InvitationID]workspace.Invitation{}}
}

func (f *Workspaces) Create(_ context.Context, ws workspace.Workspace) error {
	if _, ok := f.byID[ws.ID]; ok {
		return fmt.Errorf("%w: workspace already exists", domain.ErrConflict)
	}
	f.byID[ws.ID] = clone(ws)
	f.order = append(f.order, ws.ID)
	return nil
}

func (f *Workspaces) FindForUpdate(ctx context.Context, scope access.WorkspaceScope) (workspace.Workspace, error) {
	return f.Find(ctx, scope)
}

func (f *Workspaces) Find(ctx context.Context, scope access.WorkspaceScope) (workspace.Workspace, error) {
	return f.FindByIDForUpdate(ctx, workspace.ID(scope.WorkspaceID()))
}

func (f *Workspaces) Save(_ context.Context, ws workspace.Workspace) error {
	if _, ok := f.byID[ws.ID]; !ok {
		return fmt.Errorf("%w: workspace", domain.ErrNotFound)
	}
	f.byID[ws.ID] = clone(ws)
	return nil
}

func (f *Workspaces) ListByPrincipal(_ context.Context, p principal.Principal) ([]workspace.Workspace, error) {
	out := []workspace.Workspace{}
	for _, id := range f.order {
		ws := f.byID[id]
		if _, ok := ws.MemberOf(p); ok {
			out = append(out, clone(ws))
		}
	}
	return out, nil
}

func (f *Workspaces) FindMembership(_ context.Context, id workspace.ID, p principal.Principal) (access.WorkspaceRole, error) {
	m, ok := f.byID[id].MemberOf(p)
	if !ok {
		return "", fmt.Errorf("%w: workspace", domain.ErrNotFound)
	}
	return m.Role, nil
}

// LockWorkspaceShared はロックを持たないので、存在だけを確かめる。
func (f *Workspaces) LockWorkspaceShared(_ context.Context, id workspace.ID) error {
	if _, ok := f.byID[id]; !ok {
		return fmt.Errorf("%w: workspace", domain.ErrNotFound)
	}
	return nil
}

// AddMember は m を足す。すでにメンバーなら何もしない。
func (f *Workspaces) AddMember(_ context.Context, id workspace.ID, m workspace.Member) error {
	ws, ok := f.byID[id]
	if !ok {
		return fmt.Errorf("%w: workspace", domain.ErrNotFound)
	}
	if _, ok := ws.MemberOf(m.Principal); ok {
		return nil
	}
	ws.Members = append(slices.Clone(ws.Members), m)
	f.byID[id] = ws
	return nil
}

func (f *Workspaces) FindByIDForUpdate(_ context.Context, id workspace.ID) (workspace.Workspace, error) {
	ws, ok := f.byID[id]
	if !ok {
		return workspace.Workspace{}, fmt.Errorf("%w: workspace", domain.ErrNotFound)
	}
	return clone(ws), nil
}

func (f *Workspaces) CreateServiceAccount(_ context.Context, a workspace.ServiceAccount) error {
	f.accounts = append(slices.Clone(f.accounts), a)
	return nil
}

func (f *Workspaces) SaveServiceAccount(_ context.Context, a workspace.ServiceAccount) error {
	i := slices.IndexFunc(f.accounts, func(x workspace.ServiceAccount) bool { return x.ID == a.ID })
	if i < 0 {
		return fmt.Errorf("%w: service account", domain.ErrNotFound)
	}
	f.accounts = slices.Clone(f.accounts)
	f.accounts[i] = a
	return nil
}

func (f *Workspaces) FindServiceAccount(ctx context.Context, scope access.WorkspaceScope, id user.ID) (workspace.ServiceAccount, error) {
	list, err := f.ListServiceAccounts(ctx, scope)
	if err != nil {
		return workspace.ServiceAccount{}, err
	}
	for _, a := range list {
		if a.ID == id && !a.IsDeleted() {
			return a, nil
		}
	}
	return workspace.ServiceAccount{}, fmt.Errorf("%w: service account", domain.ErrNotFound)
}

func (f *Workspaces) ListServiceAccounts(_ context.Context, scope access.WorkspaceScope) ([]workspace.ServiceAccount, error) {
	out := []workspace.ServiceAccount{}
	for _, a := range f.accounts {
		if a.WorkspaceID == workspace.ID(scope.WorkspaceID()) {
			out = append(out, a)
		}
	}
	return out, nil
}

func (f *Workspaces) CreateInvitation(_ context.Context, inv workspace.Invitation) error {
	if _, ok := f.invs[inv.ID]; ok {
		return fmt.Errorf("%w: invitation already exists", domain.ErrConflict)
	}
	if inv.Status.IsPending() && f.hasPending(inv.WorkspaceID, inv.Email) {
		return fmt.Errorf("%w: pending invitation already exists", domain.ErrConflict)
	}
	f.invs[inv.ID] = inv
	f.invOrder = append(f.invOrder, inv.ID)
	return nil
}

func (f *Workspaces) SaveInvitation(_ context.Context, inv workspace.Invitation) error {
	if _, ok := f.invs[inv.ID]; !ok {
		return fmt.Errorf("%w: invitation", domain.ErrNotFound)
	}
	f.invs[inv.ID] = inv
	return nil
}

func (f *Workspaces) FindInvitationForUpdate(ctx context.Context, scope access.WorkspaceScope, id workspace.InvitationID) (workspace.Invitation, error) {
	inv, err := f.FindInvitationForInviteeForUpdate(ctx, id)
	if err != nil {
		return workspace.Invitation{}, err
	}
	if inv.WorkspaceID != workspace.ID(scope.WorkspaceID()) {
		return workspace.Invitation{}, fmt.Errorf("%w: invitation", domain.ErrNotFound)
	}
	return inv, nil
}

func (f *Workspaces) FindInvitationForInviteeForUpdate(_ context.Context, id workspace.InvitationID) (workspace.Invitation, error) {
	inv, ok := f.invs[id]
	if !ok {
		return workspace.Invitation{}, fmt.Errorf("%w: invitation", domain.ErrNotFound)
	}
	return inv, nil
}

func (f *Workspaces) ListInvitations(_ context.Context, scope access.WorkspaceScope) ([]workspace.Invitation, error) {
	out := []workspace.Invitation{}
	for _, id := range f.invOrder {
		if inv := f.invs[id]; inv.WorkspaceID == workspace.ID(scope.WorkspaceID()) {
			out = append(out, inv)
		}
	}
	return out, nil
}

func (f *Workspaces) HasPendingInvitation(_ context.Context, ws workspace.ID, email user.Email) (bool, error) {
	return f.hasPending(ws, email), nil
}

func (f *Workspaces) ListPendingInvitationsFor(_ context.Context, email user.Email) ([]appworkspace.InvitationWithWorkspace, error) {
	out := []appworkspace.InvitationWithWorkspace{}
	for _, id := range f.invOrder {
		if inv := f.invs[id]; inv.Status.IsPending() && inv.Email == email {
			out = append(out, appworkspace.InvitationWithWorkspace{Invitation: inv, WorkspaceName: f.byID[inv.WorkspaceID].Name})
		}
	}
	return out, nil
}

func (f *Workspaces) hasPending(ws workspace.ID, email user.Email) bool {
	for _, inv := range f.invs {
		if inv.WorkspaceID == ws && inv.Email == email && inv.Status.IsPending() {
			return true
		}
	}
	return false
}

// Tx は fn がエラーを返したらこのフェイクの中身を呼び出し前に戻す app.TxRunner を返す。
// ネストした呼び出しは外側に参加する。app.AfterCommit で登録した処理は、fn が成功したときだけ呼ぶ。
func (f *Workspaces) Tx() app.TxRunner { return tx{f: f} }

type tx struct{ f *Workspaces }

type txKey struct{}

func (t tx) InTx(ctx context.Context, fn func(context.Context) error) error {
	if InTx(ctx) {
		return fn(ctx)
	}
	byID, order := maps.Clone(t.f.byID), slices.Clone(t.f.order)
	invs, invOrder := maps.Clone(t.f.invs), slices.Clone(t.f.invOrder)
	accounts := slices.Clone(t.f.accounts)
	actx, runAfterCommit := app.WithAfterCommit(ctx)
	if err := fn(context.WithValue(actx, txKey{}, true)); err != nil {
		t.f.byID, t.f.order = byID, order
		t.f.invs, t.f.invOrder = invs, invOrder
		t.f.accounts = accounts
		return err
	}
	runAfterCommit()
	return nil
}

// InTx は ctx が Tx のトランザクションの中かを返す。
func InTx(ctx context.Context) bool {
	in, _ := ctx.Value(txKey{}).(bool)
	return in
}

// clone は Members を共有しないコピーを返す。
func clone(ws workspace.Workspace) workspace.Workspace {
	ws.Members = slices.Clone(ws.Members)
	return ws
}

var _ appworkspace.Repository = (*Workspaces)(nil)
