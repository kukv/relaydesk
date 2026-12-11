package appsearch_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	appsearch "github.com/kukv/relaydesk/server/internal/app/search"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/search"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type fakeScopes struct{ member user.ID }

func (f fakeScopes) Scope(_ context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error) {
	if actor != f.member {
		return access.WorkspaceScope{}, domain.ErrNotFound
	}
	return access.GrantWorkspace(uuid.UUID(ws), actor.Principal(), access.RoleMember), nil
}

type fakeRepo struct {
	tasks    []appsearch.TaskHit
	comments []appsearch.CommentHit
	called   bool
}

func (r *fakeRepo) Tasks(context.Context, access.WorkspaceScope, search.Query, int) ([]appsearch.TaskHit, error) {
	r.called = true
	return r.tasks, nil
}

func (r *fakeRepo) Comments(context.Context, access.WorkspaceScope, search.Query, int) ([]appsearch.CommentHit, error) {
	r.called = true
	return r.comments, nil
}

// メンバーでない人は ErrNotFound で、リポジトリは引かない。
func TestSearch_NonMemberIsNotFound(t *testing.T) {
	repo := &fakeRepo{}
	svc := appsearch.NewService(repo, fakeScopes{member: user.NewID()})
	q, _ := search.NewQuery("x")
	if _, err := svc.Search(context.Background(), user.NewID(), workspace.NewID(), q); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
	if repo.called {
		t.Error("repository must not be queried for a non-member")
	}
}

// コメントの当たりには、本文のうち一致した周りの抜粋が付く。
func TestSearch_CommentExcerpt(t *testing.T) {
	me := user.NewID()
	body, _ := comment.NewBody(strings.Repeat("あ", 100) + "ログイン" + strings.Repeat("い", 100))
	repo := &fakeRepo{comments: []appsearch.CommentHit{{Body: body}}}
	svc := appsearch.NewService(repo, fakeScopes{member: me})
	q, _ := search.NewQuery("ログイン")
	got, err := svc.Search(context.Background(), me, workspace.NewID(), q)
	if err != nil || len(got.Comments) != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	want := "…" + strings.Repeat("あ", 40) + "ログイン" + strings.Repeat("い", 40) + "…"
	if got.Comments[0].Excerpt != want {
		t.Errorf("excerpt = %q, want %q", got.Comments[0].Excerpt, want)
	}
}
