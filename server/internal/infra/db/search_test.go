package db_test

import (
	"context"
	"fmt"
	"testing"

	appsearch "github.com/kukv/relaydesk/server/internal/app/search"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/search"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/infra/db"
)

func mustQuery(t *testing.T, raw string) search.Query {
	t.Helper()
	q, err := search.NewQuery(raw)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// newTaskWithBody は本文付きのタスクを作って保存する。
func (f taskFixture) newTaskWithBody(t *testing.T, p project.Project, number int, title, body string) task.Task {
	t.Helper()
	n, _ := task.NewNumber(number)
	ti, _ := task.NewTitle(title)
	b, err := task.NewBody(body)
	if err != nil {
		t.Fatal(err)
	}
	tk, err := task.Create(ownerScope(p, f.a), n, ti, b, f.st, task.Task{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	f.save(t, p, tk)
	return tk
}

func taskTitles(hits []appsearch.TaskHit) []string {
	out := make([]string, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.Title.String())
	}
	return out
}

// 日本語は部分一致で引け、タイトルでも本文でも当たる。結果にはタスクの今のキーが付く。
func TestSearch_JapanesePartialMatch(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewSearchRepository(f.gdb)
	f.newTaskWithBody(t, f.pub, 1, "ログイン画面の修正", "")
	f.newTaskWithBody(t, f.pub, 2, "無関係", "本文にエラー表示の話がある")

	for _, kw := range []string{"ログイン", "画面の"} {
		hits, err := repo.Tasks(ctx, f.a, mustQuery(t, kw), 50)
		if err != nil || len(hits) != 1 || hits[0].Title.String() != "ログイン画面の修正" {
			t.Fatalf("%q: %v, %v", kw, taskTitles(hits), err)
		}
		if hits[0].Key.String() != "PUB-1" {
			t.Errorf("key = %s, want PUB-1", hits[0].Key)
		}
	}
	hits, err := repo.Tasks(ctx, f.a, mustQuery(t, "エラー表示"), 50)
	if err != nil || len(hits) != 1 || hits[0].Title.String() != "無関係" {
		t.Errorf("body match: %v, %v", taskTitles(hits), err)
	}
}

// % と _ と \ は文字そのものとして引く。100% は 100%達成 に当たり、1000 には当たらない。
func TestSearch_PercentIsLiteral(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewSearchRepository(f.gdb)
	f.newTaskWithBody(t, f.pub, 1, "100%達成", "")
	f.newTaskWithBody(t, f.pub, 2, "1000件", "")
	f.newTaskWithBody(t, f.pub, 3, "a_b と a\\b", "")
	f.newTaskWithBody(t, f.pub, 4, "axb", "")

	hits, err := repo.Tasks(ctx, f.a, mustQuery(t, "100%"), 50)
	if err != nil || len(hits) != 1 || hits[0].Title.String() != "100%達成" {
		t.Errorf("100%%: %v, %v", taskTitles(hits), err)
	}
	hits, err = repo.Tasks(ctx, f.a, mustQuery(t, "a_b"), 50)
	if err != nil || len(hits) != 1 || hits[0].Key.String() != "PUB-3" {
		t.Errorf("a_b: %v, %v", taskTitles(hits), err)
	}
	hits, err = repo.Tasks(ctx, f.a, mustQuery(t, `a\b`), 50)
	if err != nil || len(hits) != 1 || hits[0].Key.String() != "PUB-3" {
		t.Errorf(`a\b: %v, %v`, taskTitles(hits), err)
	}
}

func TestSearch_CaseInsensitiveASCII(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewSearchRepository(f.gdb)
	tk := f.newTaskWithBody(t, f.pub, 1, "Fix LOGIN page", "")
	cr := db.NewCommentRepository(f.gdb)
	f.newComment(t, cr, f.pub, tk, "Login is broken")

	hits, err := repo.Tasks(ctx, f.a, mustQuery(t, "login"), 50)
	if err != nil || len(hits) != 1 {
		t.Errorf("tasks: %v, %v", taskTitles(hits), err)
	}
	ch, err := repo.Comments(ctx, f.a, mustQuery(t, "LOGIN"), 50)
	if err != nil || len(ch) != 1 || ch[0].Key.String() != "PUB-1" || ch[0].TaskTitle.String() != "Fix LOGIN page" {
		t.Errorf("comments: %+v, %v", ch, err)
	}
}

// 削除済みのコメントは当たらない。
func TestSearch_ExcludesDeletedComments(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewSearchRepository(f.gdb)
	cr := db.NewCommentRepository(f.gdb)
	tk := f.newTaskWithBody(t, f.pub, 1, "タスク", "")
	keep := f.newComment(t, cr, f.pub, tk, "残るコメント キーワード")
	gone := f.newComment(t, cr, f.pub, tk, "消すコメント キーワード")
	if err := f.gdb.Exec("UPDATE comments SET deleted = true, body = '' WHERE id = ?", gone.ID.String()).Error; err != nil {
		t.Fatal(err)
	}

	got, err := repo.Comments(ctx, f.a, mustQuery(t, "キーワード"), 50)
	if err != nil || len(got) != 1 || got[0].CommentID != keep.ID {
		t.Errorf("got %+v, %v", got, err)
	}
}

// 結果は 50 件までで、新しいものから返る。
func TestSearch_LimitsTo50(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewSearchRepository(f.gdb)
	cr := db.NewCommentRepository(f.gdb)
	var last task.Task
	for i := 1; i <= 51; i++ {
		last = f.newTaskWithBody(t, f.pub, i, fmt.Sprintf("検索対象 %d", i), "")
		f.newComment(t, cr, f.pub, last, fmt.Sprintf("検索対象のコメント %d", i))
	}

	hits, err := repo.Tasks(ctx, f.a, mustQuery(t, "検索対象"), 50)
	if err != nil || len(hits) != 50 || hits[0].TaskID != last.ID {
		t.Errorf("tasks: %d, %v", len(hits), err)
	}
	ch, err := repo.Comments(ctx, f.a, mustQuery(t, "検索対象"), 50)
	if err != nil || len(ch) != 50 || ch[0].TaskID != last.ID {
		t.Errorf("comments: %d, %v", len(ch), err)
	}
}

// 非公開プロジェクトのタスクとコメントは、参加者でない人(ワークスペース管理者を含む)には出ず、別のワークスペースの
// 行為者には何も出ない。
func TestSearch_HidesPrivateAndOtherWorkspace(t *testing.T) {
	ctx := context.Background()
	f := newTaskFixture(t)
	repo := db.NewSearchRepository(f.gdb)
	cr := db.NewCommentRepository(f.gdb)
	pubTask := f.newTaskWithBody(t, f.pub, 1, "秘密の公開", "")
	privTask := f.newTaskWithBody(t, f.priv, 1, "秘密の非公開", "")
	f.newComment(t, cr, f.pub, pubTask, "秘密 公開側")
	f.newComment(t, cr, f.priv, privTask, "秘密 非公開側")
	outsider := access.GrantWorkspace(f.a.WorkspaceID(), user.NewID().Principal(), access.RoleAdmin)
	q := mustQuery(t, "秘密")

	for name, c := range map[string]struct {
		scope access.WorkspaceScope
		tasks int
		cmts  int
	}{"owner": {f.a, 2, 2}, "outsider": {outsider, 1, 1}, "other workspace": {f.b, 0, 0}} {
		th, err := repo.Tasks(ctx, c.scope, q, 50)
		if err != nil || len(th) != c.tasks {
			t.Errorf("%s tasks: %v, %v", name, taskTitles(th), err)
		}
		ch, err := repo.Comments(ctx, c.scope, q, 50)
		if err != nil || len(ch) != c.cmts {
			t.Errorf("%s comments: %d, %v", name, len(ch), err)
		}
	}
}
