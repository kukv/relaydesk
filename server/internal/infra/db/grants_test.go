package db_test

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/infra/db"
	"github.com/kukv/relaydesk/server/internal/infra/db/dbtest"
)

// isInsufficientPrivilege は err が権限不足(42501)かを返す。
func isInsufficientPrivilege(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42501"
}

// ロールが無い環境(ローカル・テスト)では付与を飛ばし、エラーにしない。ロールはクラスタ全体のもので、ほかのテストが
// db.MCPRole を作っていることがあるので、無い名前のロールで確かめる。
func TestApplyMCPGrants_NoRole(t *testing.T) {
	gdb := dbtest.New(t)
	if err := db.ApplyGrants(gdb, "relaydesk_no_such_role", []db.TableGrant{{Table: "tasks", Privileges: "SELECT"}}); err != nil {
		t.Fatalf("ApplyGrants = %v, want nil", err)
	}
}

// 絞ったロールは、一覧にあるテーブルの、一覧にある操作だけができる。秘密を持つ表と run の内部は読めず、users は書けず、
// 表は作れない。
func TestApplyMCPGrants_Restricts(t *testing.T) {
	_, restricted := dbtest.NewMCP(t)
	for _, table := range []string{
		"github_apps", "github_review_apps", "github_app_intents", "github_installations", "data_migrations", "agent_run_steps", "agent_token_usage",
	} {
		var n int64
		if err := restricted.Table(table).Count(&n).Error; !isInsufficientPrivilege(err) {
			t.Errorf("SELECT %s: err = %v, want 42501", table, err)
		}
	}
	if err := restricted.Exec("UPDATE users SET display_name = display_name").Error; !isInsufficientPrivilege(err) {
		t.Errorf("UPDATE users: err = %v, want 42501", err)
	}
	for _, table := range []string{"users", "tasks"} {
		var n int64
		if err := restricted.Table(table).Count(&n).Error; err != nil {
			t.Errorf("SELECT %s: %v", table, err)
		}
	}
	if err := restricted.Exec("CREATE TABLE mcp_probe (id int)").Error; !isInsufficientPrivilege(err) {
		t.Errorf("CREATE TABLE: err = %v, want 42501", err)
	}
}

// hasPrivilege は role が table に privilege を持つかを返す。
func hasPrivilege(t *testing.T, gdb *gorm.DB, role, table, privilege string) bool {
	t.Helper()
	var ok bool
	if err := gdb.Raw("SELECT has_table_privilege(?, ?, ?)", role, table, privilege).Scan(&ok).Error; err != nil {
		t.Fatal(err)
	}
	return ok
}

// hasAnyColumnPrivilege は role が table のどれかの列に privilege を持つか(表単位の付与を含む)を返す。
func hasAnyColumnPrivilege(t *testing.T, gdb *gorm.DB, role, table, privilege string) bool {
	t.Helper()
	var ok bool
	if err := gdb.Raw("SELECT has_any_column_privilege(?, ?, ?)", role, table, privilege).Scan(&ok).Error; err != nil {
		t.Fatal(err)
	}
	return ok
}

// 付与は何度流しても同じ結果になり、一覧から外したテーブル・操作の権限(列単位の付与を含む)は外れる。INSERT を付けたテーブルのシーケンスは使える。
func TestApplyMCPGrants_Idempotent(t *testing.T) {
	gdb := dbtest.New(t)
	const role = "relaydesk_grant_probe"
	var exists bool
	if err := gdb.Raw("SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = ?)", role).Scan(&exists).Error; err != nil {
		t.Fatal(err)
	}
	if !exists {
		if err := gdb.Exec(`CREATE ROLE "` + role + `" NOLOGIN`).Error; err != nil {
			t.Fatal(err)
		}
	}
	wide := []db.TableGrant{
		{Table: "tasks", Privileges: "SELECT, UPDATE"},
		{Table: "outbox", Privileges: "SELECT, INSERT"},
		{Table: "workspaces", Privileges: "SELECT, UPDATE (updated_at)"},
	}
	if err := db.ApplyGrants(gdb, role, wide); err != nil {
		t.Fatal(err)
	}
	var seqUsage bool
	if err := gdb.Raw("SELECT has_sequence_privilege(?, pg_get_serial_sequence('outbox', 'seq'), 'USAGE')", role).Scan(&seqUsage).Error; err != nil {
		t.Fatal(err)
	}
	if !seqUsage || !hasPrivilege(t, gdb, role, "outbox", "INSERT") || !hasPrivilege(t, gdb, role, "tasks", "UPDATE") ||
		!hasAnyColumnPrivilege(t, gdb, role, "workspaces", "UPDATE") {
		t.Fatalf("wide grants not applied: seq=%v", seqUsage)
	}

	narrow := []db.TableGrant{{Table: "tasks", Privileges: "SELECT"}}
	for range 2 {
		if err := db.ApplyGrants(gdb, role, narrow); err != nil {
			t.Fatal(err)
		}
	}
	if !hasPrivilege(t, gdb, role, "tasks", "SELECT") {
		t.Error("tasks SELECT が外れた")
	}
	for _, p := range []struct{ table, privilege string }{{"tasks", "UPDATE"}, {"outbox", "SELECT"}, {"outbox", "INSERT"}} {
		if hasPrivilege(t, gdb, role, p.table, p.privilege) {
			t.Errorf("%s %s が残っている", p.table, p.privilege)
		}
	}
	if hasAnyColumnPrivilege(t, gdb, role, "workspaces", "UPDATE") {
		t.Error("workspaces の列単位の UPDATE が残っている")
	}
	if err := gdb.Raw("SELECT has_sequence_privilege(?, pg_get_serial_sequence('outbox', 'seq'), 'USAGE')", role).Scan(&seqUsage).Error; err != nil {
		t.Fatal(err)
	}
	if seqUsage {
		t.Error("outbox のシーケンスの USAGE が残っている")
	}
}

// 起動時の migrate が付与を揃える(ロールがあれば、外れた権限も戻る)。
func TestMigrate_AppliesMCPGrants(t *testing.T) {
	owner, _ := dbtest.NewMCP(t)
	if err := owner.Exec(`REVOKE SELECT ON tasks FROM "` + db.MCPRole + `"`).Error; err != nil {
		t.Fatal(err)
	}
	if hasPrivilege(t, owner, db.MCPRole, "tasks", "SELECT") {
		t.Fatal("REVOKE が効いていない")
	}
	if err := db.Migrate(owner); err != nil {
		t.Fatal(err)
	}
	if !hasPrivilege(t, owner, db.MCPRole, "tasks", "SELECT") {
		t.Error("migrate の後も tasks の SELECT が戻らない")
	}
}

// 行ロックのためだけの表(workspaces・statuses・labels・teams・milestones)は、FOR SHARE で押さえられるが、名前などの列は書けない。
// スキーマの CREATE も持たない。
func TestApplyMCPGrants_LockOnlyTables(t *testing.T) {
	owner, restricted := dbtest.NewMCP(t)
	for _, table := range []string{"workspaces", "statuses", "labels", "teams", "milestones"} {
		if err := restricted.Exec(`UPDATE "` + table + `" SET name = name`).Error; !isInsufficientPrivilege(err) {
			t.Errorf("UPDATE %s SET name: err = %v, want 42501", table, err)
		}
		err := restricted.Transaction(func(tx *gorm.DB) error {
			return tx.Exec(`SELECT id FROM "` + table + `" FOR SHARE`).Error
		})
		if err != nil {
			t.Errorf("SELECT %s FOR SHARE: %v", table, err)
		}
	}
	var canCreate bool
	if err := owner.Raw("SELECT has_schema_privilege(?, 'public', 'CREATE')", db.MCPRole).Scan(&canCreate).Error; err != nil {
		t.Fatal(err)
	}
	if canCreate {
		t.Error("public スキーマの CREATE を持っている")
	}
}

// UPDATE を列に絞った表は、経路が書く列のほかは書けない。接続を別の利用者に付け替えることも、プロジェクトの公開範囲を
// 変えることもできない。
func TestApplyMCPGrants_ColumnUpdates(t *testing.T) {
	_, restricted := dbtest.NewMCP(t)
	for _, stmt := range []string{
		"UPDATE oauth_connections SET user_id = user_id",
		"UPDATE projects SET visibility = visibility",
		"UPDATE oauth_tokens SET connection_id = connection_id",
		"UPDATE oauth_codes SET redirect_uri = redirect_uri",
		"UPDATE tasks SET project_id = project_id",
		"UPDATE tasks SET workspace_id = workspace_id",
	} {
		if err := restricted.Exec(stmt).Error; !isInsufficientPrivilege(err) {
			t.Errorf("%s: err = %v, want 42501", stmt, err)
		}
	}
	for _, stmt := range []string{
		"UPDATE oauth_connections SET last_used_at = last_used_at",
		"UPDATE projects SET next_task_number = next_task_number",
		"UPDATE oauth_tokens SET used_at = used_at",
		"UPDATE oauth_codes SET used_at = used_at",
		"UPDATE tasks SET title = title, updated_at = updated_at",
	} {
		if err := restricted.Exec(stmt).Error; err != nil {
			t.Errorf("%s: %v", stmt, err)
		}
	}
}

// inheritSchemaCreate は、public の CREATE を持つ親のロールを作って db.MCPRole に継承させる(付与の REVOKE では外れない
// CREATE の残り方)。後片付けで継承と親のロールを消す。
func inheritSchemaCreate(t *testing.T, owner *gorm.DB) {
	t.Helper()
	const parent = "relaydesk_mcp_parent_probe"
	stmts := []string{
		`CREATE ROLE "` + parent + `" NOLOGIN`,
		`GRANT CREATE ON SCHEMA public TO "` + parent + `"`,
		`GRANT "` + parent + `" TO "` + db.MCPRole + `"`,
	}
	t.Cleanup(func() {
		for _, s := range []string{
			`REVOKE "` + parent + `" FROM "` + db.MCPRole + `"`,
			`REVOKE CREATE ON SCHEMA public FROM "` + parent + `"`,
			`DROP ROLE "` + parent + `"`,
		} {
			if err := owner.Exec(s).Error; err != nil {
				t.Errorf("cleanup %s: %v", s, err)
			}
		}
	})
	for _, s := range stmts {
		if err := owner.Exec(s).Error; err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

// CREATE が継承で残っていても、migrate は失敗せず(server・worker・agent は起動する)、持ち主として流す SQL を Warn に残す。
func TestMigrate_WarnsWhenSchemaCreateRemains(t *testing.T) {
	owner, _ := dbtest.NewMCP(t)
	inheritSchemaCreate(t, owner)
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	if err := db.Migrate(owner); err != nil {
		t.Fatalf("Migrate = %v, want nil", err)
	}
	if out := buf.String(); !strings.Contains(out, "level=WARN") || !strings.Contains(out, "REVOKE CREATE ON SCHEMA public FROM PUBLIC") {
		t.Errorf("warn log = %q", out)
	}
}

// mcp モードの起動時の確かめ: 接続したロールが CREATE を持っていればエラー、持っていなければ通る。
func TestRequireNoSchemaCreate(t *testing.T) {
	owner, restricted := dbtest.NewMCP(t)
	if err := db.RequireNoSchemaCreate(restricted); err != nil {
		t.Fatalf("restricted: %v", err)
	}
	inheritSchemaCreate(t, owner)
	if err := db.RequireNoSchemaCreate(restricted); err == nil {
		t.Error("CREATE を継承したロールで err = nil")
	}
}
