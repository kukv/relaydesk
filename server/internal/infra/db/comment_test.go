package db_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/comment"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

func (f taskFixture) newComment(t *testing.T, repo *db.CommentRepository, p project.Project, tk task.Task, raw string) comment.Comment {
	t.Helper()
	body, err := comment.NewBody(raw)
	if err != nil {
		t.Fatal(err)
	}
	c, err := comment.Create(ownerScope(p, f.a), tk, comment.Comment{}, false, body)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	return c
}

// 参加者でない人のスコープでは、非公開プロジェクトのタスクのコメントは無いコメントと同じ ErrNotFound になる。
func TestCommentRepository_LocateTaskHidesPrivate(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewCommentRepository(f.gdb)
	pubTask, privTask := f.newTask(t, f.pub, 1, "公開"), f.newTask(t, f.priv, 1, "非公開")
	f.save(t, f.pub, pubTask)
	f.save(t, f.priv, privTask)
	onPub := f.newComment(t, repo, f.pub, pubTask, "公開のコメント")
	onPriv := f.newComment(t, repo, f.priv, privTask, "非公開のコメント")
	outsider := access.GrantWorkspace(f.a.WorkspaceID(), user.NewID().Principal(), access.RoleAdmin)

	if id, err := repo.LocateTask(ctx, outsider, onPub.ID); err != nil || id != pubTask.ID {
		t.Errorf("public: %v, %v", id, err)
	}
	if _, err := repo.LocateTask(ctx, outsider, onPriv.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("private for a non-participant: got %v, want ErrNotFound", err)
	}
	if id, err := repo.LocateTask(ctx, f.a, onPriv.ID); err != nil || id != privTask.ID {
		t.Errorf("private for the owner: %v, %v", id, err)
	}
	if _, err := repo.LocateTask(ctx, f.b, onPub.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("another workspace: got %v, want ErrNotFound", err)
	}
}

// 編集・削除を保存して作成順に読み戻せる。削除済みは本文が空で印が立ち、行は残る。別のプロジェクトのスコープでは
// 押さえられない。
func TestCommentRepository_SaveAndList(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewCommentRepository(f.gdb)
	tk := f.newTask(t, f.pub, 1, "タスク")
	f.save(t, f.pub, tk)
	ps := ownerScope(f.pub, f.a)
	first := f.newComment(t, repo, f.pub, tk, "最初")
	second := f.newComment(t, repo, f.pub, tk, "二番目")

	if _, err := repo.FindForUpdate(ctx, ownerScope(f.priv, f.a), first.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("other project's scope: got %v, want ErrNotFound", err)
	}
	if _, err := repo.ListByTask(ctx, ownerScope(f.priv, f.a), tk.ID); err != nil {
		t.Fatal(err)
	}
	cur, err := repo.FindForUpdate(ctx, ps, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := comment.NewBody("直した")
	edited, err := cur.Edit(ps, body, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, ps, edited); err != nil {
		t.Fatal(err)
	}
	deleted, err := second.Delete(ps)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, ps, deleted); err != nil {
		t.Fatal(err)
	}

	list, err := repo.ListByTask(ctx, ps, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Comment.ID != first.ID || list[1].Comment.ID != second.ID {
		t.Fatalf("list = %+v", list)
	}
	if got := list[0].Comment; got.Body.String() != "直した" || got.EditedAt.IsZero() || got.Deleted || got.Author != f.alice.ID.Principal() {
		t.Errorf("edited = %+v", got)
	}
	if got := list[1].Comment; got.Body.String() != "" || !got.Deleted {
		t.Errorf("deleted = %+v", got)
	}
	if list[0].CreatedAt.IsZero() {
		t.Error("createdAt is zero")
	}
	if other, err := repo.ListByTask(ctx, ownerScope(f.priv, f.a), tk.ID); err != nil || len(other) != 0 {
		t.Errorf("other project's scope: %+v, %v", other, err)
	}
}

// ルールのコメントを保存して読むと、Rule が戻り、Author はゼロ値。人のコメントは Rule がゼロ値のまま。
func TestCommentRepository_RuleAuthorRoundTrip(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewCommentRepository(f.gdb)
	tk := f.newTask(t, f.pub, 1, "タスク")
	f.save(t, f.pub, tk)
	human := f.newComment(t, repo, f.pub, tk, "人")
	body, _ := comment.NewBody("自動")
	rule := uuid.New()
	byRule := comment.PostByRule(tk.WorkspaceID, tk.ID, rule, body)
	if err := repo.Create(ctx, byRule); err != nil {
		t.Fatal(err)
	}
	list, err := repo.ListByTask(ctx, ownerScope(f.pub, f.a), tk.ID)
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	got := map[comment.ID]comment.Comment{list[0].Comment.ID: list[0].Comment, list[1].Comment.ID: list[1].Comment}
	if c := got[byRule.ID]; !c.ByRule() || c.Rule != rule || c.Author != (principal.Principal{}) || c.Body.String() != "自動" {
		t.Errorf("rule's comment = %+v", c)
	}
	if c := got[human.ID]; c.ByRule() || c.Author != human.Author {
		t.Errorf("human's comment = %+v", c)
	}
}

// sqlRecorder は実行した SQL を控える。
type sqlRecorder struct {
	logger.Interface
	sqls *[]string
}

func (r sqlRecorder) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	*r.sqls = append(*r.sqls, sql)
}

// コメントの一覧は LIMIT を掛けて読み、新しい方から区切って古い順に返す。
func TestCommentRepository_ListPageByTask(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewCommentRepository(f.gdb)
	tk := f.newTask(t, f.pub, 1, "タスク")
	f.save(t, f.pub, tk)
	ps := ownerScope(f.pub, f.a)
	var ids []comment.ID
	for range 3 {
		ids = append(ids, f.newComment(t, repo, f.pub, tk, "本文").ID)
	}
	size, err := task.NewPageSize(2)
	if err != nil {
		t.Fatal(err)
	}

	var sqls []string
	recorded := db.NewCommentRepository(f.gdb.Session(&gorm.Session{Logger: sqlRecorder{Interface: logger.Discard, sqls: &sqls}}))
	first, older, err := recorded.ListPageByTask(ctx, ps, tk.ID, comment.Cursor{}, size)
	if err != nil || len(first) != 2 || first[0].Comment.ID != ids[1] || first[1].Comment.ID != ids[2] || older != 1 {
		t.Fatalf("page 1 = %+v, older %d, %v", first, older, err)
	}
	if len(sqls) == 0 || !strings.Contains(sqls[0], "LIMIT 3") {
		t.Errorf("sql = %q, want LIMIT 3", sqls)
	}
	rest, older, err := repo.ListPageByTask(ctx, ps, tk.ID, comment.CursorBefore(first[0].CreatedAt, first[0].Comment.ID), size)
	if err != nil || len(rest) != 1 || rest[0].Comment.ID != ids[0] || older != 0 {
		t.Errorf("page 2 = %+v, older %d, %v", rest, older, err)
	}
	if other, _, err := repo.ListPageByTask(ctx, ownerScope(f.priv, f.a), tk.ID, comment.Cursor{}, size); err != nil || len(other) != 0 {
		t.Errorf("another project = %+v, %v", other, err)
	}
}
