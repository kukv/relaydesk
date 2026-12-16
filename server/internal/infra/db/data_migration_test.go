package db_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/agentrun"
	"github.com/kukv/relaydesk/server/internal/domain/color"
	"github.com/kukv/relaydesk/server/internal/domain/status"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// legacyDefaults は分類を増やす前の既定のステータス(7 つ)。
func legacyDefaults(t *testing.T, ws workspace.ID) status.Set {
	t.Helper()
	defs := []struct {
		name, color string
		cat         status.Category
		duplicate   bool
	}{
		{"Backlog", "#94a3b8", status.CategoryNotStarted, false},
		{"ToDo", "#64748b", status.CategoryNotStarted, false},
		{"実装中", "#2563eb", status.CategoryInProgress, false},
		{"レビュー待ち", "#d97706", status.CategoryInReview, false},
		{"完了", "#16a34a", status.CategoryDone, false},
		{"Cancel", "#9ca3af", status.CategoryCanceled, false},
		{"Duplicate", "#9ca3af", status.CategoryCanceled, true},
	}
	out := make([]status.Status, 0, len(defs))
	for i, d := range defs {
		n, err := status.NewName(d.name)
		if err != nil {
			t.Fatal(err)
		}
		c, err := color.New(d.color)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, status.Status{ID: status.NewID(), WorkspaceID: ws, Name: n, Color: c, Category: d.cat, Duplicate: d.duplicate, Position: i})
	}
	return status.Set{Statuses: out}
}

// seedWorkspaceWithStatuses はワークスペースを 1 つ作り、set(ws の ID を受けて作る)のステータスを入れる。
func seedWorkspaceWithStatuses(t *testing.T, gdb *gorm.DB, name string, set func(workspace.ID) status.Set) (*db.StatusRepository, access.WorkspaceScope) {
	t.Helper()
	users := db.NewUserRepository(gdb)
	repo := db.NewStatusRepository(gdb)
	alice := saveUser(t, users, "a-"+name, "Alice", true)
	ws := createWorkspace(t, db.NewWorkspaceRepository(gdb), alice, name)
	if err := repo.InsertDefaults(context.Background(), set(ws.ID)); err != nil {
		t.Fatal(err)
	}
	return repo, adminScope(ws, alice)
}

// assertMatchesDefaults は set の名前・色・分類・重複扱い・並び順が新しい既定値と同じことを確かめる。
func assertMatchesDefaults(t *testing.T, set status.Set) {
	t.Helper()
	want := status.Defaults(workspace.ID{}).Statuses
	if len(set.Statuses) != len(want) {
		t.Fatalf("got %d statuses, want %d: %+v", len(set.Statuses), len(want), set.Statuses)
	}
	for i, got := range set.Statuses {
		w := want[i]
		if got.Name != w.Name || got.Color != w.Color || got.Category != w.Category || got.Duplicate != w.Duplicate || got.Position != i {
			t.Errorf("status[%d] = %s %s %s dup=%v pos=%d, want %s %s %s dup=%v pos=%d",
				i, got.Name, got.Color, got.Category, got.Duplicate, got.Position, w.Name, w.Color, w.Category, w.Duplicate, i)
		}
	}
}

// 旧既定値のワークスペースは新しい既定値になり、元の行の ID は変わらない(タスクの status_id がそのまま指す)。
func TestUpgradeStatusCategories_ExistingWorkspace(t *testing.T) {
	gdb := dbtest.New(t)
	var legacy status.Set
	repo, scope := seedWorkspaceWithStatuses(t, gdb, "Legacy", func(ws workspace.ID) status.Set {
		legacy = legacyDefaults(t, ws)
		return legacy
	})

	if err := gdb.Transaction(db.UpgradeStatusCategories); err != nil {
		t.Fatal(err)
	}

	got := loadSet(t, repo, scope)
	assertMatchesDefaults(t, got)
	byName := map[string]status.ID{}
	for _, s := range got.Statuses {
		byName[s.Name.String()] = s.ID
	}
	for old, now := range map[string]string{
		"Backlog": "Backlog", "ToDo": "ToDo", "実装中": "In Progress", "レビュー待ち": "In Review",
		"完了": "Done", "Cancel": "Cancel", "Duplicate": "Duplicate",
	} {
		var oldID status.ID
		for _, s := range legacy.Statuses {
			if s.Name.String() == old {
				oldID = s.ID
			}
		}
		if byName[now] != oldID {
			t.Errorf("%s -> %s: id changed from %v to %v", old, now, oldID, byName[now])
		}
	}
}

// 既定値で作ったワークスペースは移行で変わらない。
func TestUpgradeStatusCategories_NewWorkspaceUntouched(t *testing.T) {
	gdb := dbtest.New(t)
	repo, scope := seedWorkspaceWithStatuses(t, gdb, "New", status.Defaults)
	before := loadSet(t, repo, scope)

	if err := gdb.Transaction(db.UpgradeStatusCategories); err != nil {
		t.Fatal(err)
	}

	after := loadSet(t, repo, scope)
	if len(after.Statuses) != len(before.Statuses) {
		t.Fatalf("got %d statuses, want %d", len(after.Statuses), len(before.Statuses))
	}
	for i := range before.Statuses {
		if after.Statuses[i] != before.Statuses[i] {
			t.Errorf("status[%d] = %+v, want %+v", i, after.Statuses[i], before.Statuses[i])
		}
	}
}

// 移行は 1 回だけ流れる。移行の後に利用者が足した「実装中」(旧既定値と同じ名前・色)は 2 回目で書き換わらない。
func TestRunDataMigrations_RunsOnce(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	repo, scope := seedWorkspaceWithStatuses(t, gdb, "Legacy", func(ws workspace.ID) status.Set { return legacyDefaults(t, ws) })

	if err := db.RunDataMigrations(gdb); err != nil {
		t.Fatal(err)
	}
	n, _ := status.NewName("実装中")
	c, _ := color.New("#2563eb")
	set, added, err := loadSet(t, repo, scope).Add(scope, n, c, status.CategoryInProgress, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveSet(ctx, scope, set); err != nil {
		t.Fatal(err)
	}
	before := loadSet(t, repo, scope)

	if err := db.RunDataMigrations(gdb); err != nil {
		t.Fatal(err)
	}

	after := loadSet(t, repo, scope)
	if len(after.Statuses) != len(before.Statuses) {
		t.Fatalf("got %d statuses, want %d", len(after.Statuses), len(before.Statuses))
	}
	for i := range before.Statuses {
		if after.Statuses[i] != before.Statuses[i] {
			t.Errorf("status[%d] = %+v, want %+v", i, after.Statuses[i], before.Statuses[i])
		}
	}
	for _, s := range after.Statuses {
		if s.ID == added.ID && (s.Name != n || s.Color != c) {
			t.Errorf("user's status changed: %s %s", s.Name, s.Color)
		}
	}
	var count int64
	if err := gdb.Table("data_migrations").Where("name = ?", "2026-12-status-categories").Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("data_migrations rows = %d, want 1", count)
	}
}

// 古い形の agents(api_key bytea NOT NULL)は、移行で api_key の列が消え、キー無しでエージェントを作れる。
// AutoMigrate は列を消さないので、移行が無いと NOT NULL の列が残って作成が失敗する。移行は 2 回流しても失敗しない。
func TestRunDataMigrations_DropsAgentAPIKey(t *testing.T) {
	ctx := context.Background()
	gdb := dbtest.New(t)
	t.Cleanup(func() { gdb.Exec("ALTER TABLE agents DROP COLUMN IF EXISTS api_key") })
	if err := gdb.Exec("ALTER TABLE agents ADD COLUMN IF NOT EXISTS api_key bytea NOT NULL").Error; err != nil {
		t.Fatal(err)
	}

	if err := db.RunDataMigrations(gdb); err != nil {
		t.Fatal(err)
	}
	if gdb.Migrator().HasColumn("agents", "api_key") {
		t.Fatal("agents.api_key must be dropped")
	}
	alice := saveUser(t, db.NewUserRepository(gdb), "a", "Alice", true)
	ws := createWorkspace(t, db.NewWorkspaceRepository(gdb), alice, "W")
	if err := db.NewAgentRepository(gdb).Create(ctx, newAgent(t, ws.ID, "coder", "Coder")); err != nil {
		t.Fatalf("create agent after the migration: %v", err)
	}

	// 記録を消して移行の本体をもう一度流しても、列が無いことで失敗しない。
	if err := gdb.Exec("DELETE FROM data_migrations WHERE name = ?", "2026-12-agent-api-key").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.RunDataMigrations(gdb); err != nil {
		t.Fatalf("second run: %v", err)
	}
}

// 古い条件(待機・実行中・CI 待ち)の索引 idx_agent_runs_active は、移行で確認待ちも含む条件に作り直す。AutoMigrate は
// 名前の同じ索引の条件を書き換えないので、移行が無いと新しい ON CONFLICT の条件と合わない。作り直した後も、入れ替えの間の
// 古い server の文(待機・実行中の条件、待機・実行中・CI 待ちの条件の ON CONFLICT)は索引を的にでき、メンションを受けられる。
func TestRunDataMigrations_RebuildsActiveRunIndex(t *testing.T) {
	gdb := dbtest.New(t)
	const name = "2026-12-agent-runs-active-waiting-reply"
	// 失敗しても後のテストが古い索引を使わないよう、移行を流し直して索引を戻す。
	t.Cleanup(func() {
		gdb.Exec("DELETE FROM data_migrations WHERE name = ?", name)
		_ = db.RunDataMigrations(gdb)
	})
	for _, q := range []string{
		"DROP INDEX idx_agent_runs_active",
		"CREATE UNIQUE INDEX idx_agent_runs_active ON agent_runs (task_id, agent_id) WHERE state = 'queued' OR state = 'running' OR state = 'waiting_ci'",
	} {
		if err := gdb.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := gdb.Exec("DELETE FROM data_migrations WHERE name = ?", name).Error; err != nil {
		t.Fatal(err)
	}

	if err := db.RunDataMigrations(gdb); err != nil {
		t.Fatal(err)
	}
	var def string
	if err := gdb.Raw("SELECT indexdef FROM pg_indexes WHERE indexname = 'idx_agent_runs_active'").Scan(&def).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(def, "'waiting_reply'") {
		t.Fatalf("indexdef = %q, want 'waiting_reply'", def)
	}

	// 古い版の CreateOrAppend の文。1 回目は足し、2 回目は同じタスク・同じエージェントの実行中の run に当たって何もしない。
	for _, where := range []string{
		"state = 'queued' OR state = 'running'",
		"state = 'queued' OR state = 'running' OR state = 'waiting_ci'",
	} {
		oldInsert := `INSERT INTO agent_runs (id, workspace_id, project_id, task_id, agent_id, requester_id, model, state, token_limit)
VALUES (?, ?, ?, ?, ?, ?, ?, 'queued', ?)
ON CONFLICT (task_id, agent_id) WHERE (` + where + `) DO NOTHING`
		taskID, agentID := uuid.New(), uuid.New()
		for i, want := range []int64{1, 0} {
			res := gdb.Exec(oldInsert, uuid.New(), uuid.New(), uuid.New(), taskID, agentID, uuid.New(),
				string(agent.DefaultModel), agentrun.DefaultTokenLimit().Int64())
			if res.Error != nil {
				t.Fatalf("old ON CONFLICT (%s) #%d: %v", where, i, res.Error)
			}
			if res.RowsAffected != want {
				t.Errorf("old ON CONFLICT (%s) #%d: rows = %d, want %d", where, i, res.RowsAffected, want)
			}
		}
	}
}

// 用途の列が無く、一意の索引がワークスペースごとの DB(0.0.13 まで)を上げると、今ある App は実装用になり、レビュー用を
// 足せる。AutoMigrate は古い索引を消さないので、migrate が消さないとレビュー用が一意の制約に当たる。2 回流しても失敗しない。
func TestMigrate_GitHubAppPurpose(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	restoreGitHubAppTables(t, f.gdb)
	app := ghApp(f.a, 42)
	if err := f.gh.SaveApp(ctx, app, f.alice.ID, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"ALTER TABLE github_apps DROP COLUMN purpose",
		"ALTER TABLE github_app_intents DROP COLUMN purpose",
		"CREATE UNIQUE INDEX idx_github_apps_workspace ON github_apps (workspace_id)",
	} {
		if err := f.gdb.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}

	if err := db.Migrate(f.gdb); err != nil {
		t.Fatal(err)
	}
	if got, _, err := f.gh.FindApp(ctx, wsID(f.a)); err != nil || got != app {
		t.Errorf("FindApp after the migration = %+v, %v", got, err)
	}
	if f.gdb.Migrator().HasIndex("github_apps", "idx_github_apps_workspace") {
		t.Error("idx_github_apps_workspace remains")
	}
	if err := f.gh.SaveApp(ctx, ghReviewerApp(f.a, 43), f.alice.ID, []byte("sealed")); err != nil {
		t.Errorf("save reviewer app after the migration: %v", err)
	}
	if err := f.gh.SaveApp(ctx, ghApp(f.a, 44), f.alice.ID, []byte("sealed")); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("second implementer after the migration: err = %v, want ErrConflict", err)
	}

	if err := db.Migrate(f.gdb); err != nil {
		t.Fatalf("second run: %v", err)
	}
}

// 新しい版が移行した後に古い版(0.0.13 まで)が起動すると、その AutoMigrate が古い索引を作り直す。次に新しい版が
// 起動したときにまた消し、レビュー用の App を足せる。
func TestMigrate_DropsRecreatedGitHubAppIndex(t *testing.T) {
	ctx := context.Background()
	f := newGitHubFixture(t)
	restoreGitHubAppTables(t, f.gdb)
	if err := f.gh.SaveApp(ctx, ghApp(f.a, 42), f.alice.ID, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(f.gdb); err != nil {
		t.Fatal(err)
	}
	if err := f.gdb.Exec("CREATE UNIQUE INDEX idx_github_apps_workspace ON github_apps (workspace_id)").Error; err != nil {
		t.Fatal(err)
	}

	if err := db.Migrate(f.gdb); err != nil {
		t.Fatal(err)
	}
	if f.gdb.Migrator().HasIndex("github_apps", "idx_github_apps_workspace") {
		t.Error("idx_github_apps_workspace remains")
	}
	if err := f.gh.SaveApp(ctx, ghReviewerApp(f.a, 43), f.alice.ID, []byte("sealed")); err != nil {
		t.Errorf("save reviewer app: %v", err)
	}
}

// restoreGitHubAppTables は、テストが失敗しても後のテストが古い形の表を使わないよう、終わりに今の形へ戻す。
func restoreGitHubAppTables(t *testing.T, gdb *gorm.DB) {
	t.Helper()
	t.Cleanup(func() {
		if err := gdb.Exec("DROP INDEX IF EXISTS idx_github_apps_workspace").Error; err != nil {
			t.Errorf("drop idx_github_apps_workspace: %v", err)
		}
		if err := db.Migrate(gdb); err != nil {
			t.Errorf("restore github app tables: %v", err)
		}
	})
}
