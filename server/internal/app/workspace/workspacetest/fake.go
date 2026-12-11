// Package workspacetest はワークスペースのユースケースのテストで使うインメモリのフェイクを提供する。
package workspacetest

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Workspaces は appworkspace.Repository のインメモリ実装。作成順に並べて返す。
type Workspaces struct {
	byID  map[workspace.ID]workspace.Workspace
	order []workspace.ID
}

func NewWorkspaces() *Workspaces {
	return &Workspaces{byID: map[workspace.ID]workspace.Workspace{}}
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

func (f *Workspaces) FindByIDForUpdate(_ context.Context, id workspace.ID) (workspace.Workspace, error) {
	ws, ok := f.byID[id]
	if !ok {
		return workspace.Workspace{}, fmt.Errorf("%w: workspace", domain.ErrNotFound)
	}
	return clone(ws), nil
}

// Tx は fn がエラーを返したらこのフェイクの中身を呼び出し前に戻す app.TxRunner を返す。
// ネストした呼び出しは外側に参加する。
func (f *Workspaces) Tx() app.TxRunner { return tx{f: f} }

type tx struct{ f *Workspaces }

type txKey struct{}

func (t tx) InTx(ctx context.Context, fn func(context.Context) error) error {
	if InTx(ctx) {
		return fn(ctx)
	}
	byID, order := maps.Clone(t.f.byID), slices.Clone(t.f.order)
	if err := fn(context.WithValue(ctx, txKey{}, true)); err != nil {
		t.f.byID, t.f.order = byID, order
		return err
	}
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
