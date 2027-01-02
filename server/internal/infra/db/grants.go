package db

import (
	"fmt"
	"log/slog"
	"strings"

	"gorm.io/gorm"
)

// MCPRole は mcp モードが接続する DB のロール。所有者ではなく、mcpGrants の付与だけを持つ。本番では CNPG が作る。
const MCPRole = "relaydesk_mcp"

// tableGrant は 1 つのテーブルに付与する権限。Privileges は GRANT にそのまま書く(例: "SELECT, INSERT")。
type tableGrant struct {
	Table      string
	Privileges string
}

// lockOnly は行ロック(FOR SHARE)のためだけの UPDATE の権限。Postgres の行ロックは、どれか 1 列の UPDATE の権限があれば
// 通る。道具の経路はこれらの行を書き換えないので、書き換えられても害の小さい updated_at の列だけにする(id・名前・設定の
// 列は書けない)。
const lockOnly = "UPDATE (updated_at)"

// taskSaveColumns は TaskRepository.Save が書き換える tasks の列(task.go の Save の Updates と同じに保つ)。行ロック
// (FOR UPDATE・FOR SHARE)もこの列の UPDATE の権限で通る。
const taskSaveColumns = "title, body, status_id, start_date, due_date, milestone_id, parent_id, properties, handed_back, updated_at"

// mcpGrants は MCPRole に付与する権限の一覧。mcp モードの道具と OAuth の口が通る経路で使うテーブルに、使う操作だけを
// 付与する。一覧に無いテーブルには何も付与しない(既定で拒否)。秘密を持つ表(GitHub の App・App の申請・レビュー用の App・
// インストール)・data_migrations は付与しない。users は SELECT だけ。
// エージェントの表は、道具の本文・コメントのメンションから run を立てる・返事を待つ run を再開する経路(appagentrun.Dispatcher。
// REST と同じに動かすため)が使うものだけを付与する: agents・agent_runs・agent_run_inputs(依頼)・agent_run_questions(待って
// いる質問を読む)・agent_run_tool_results(再開で待っていた道具の結果を足す)と、agent_settings の SELECT(秘密を持たず、
// 新しい run のトークンの上限とレビュー役を読む)。手(agent_run_steps)・トークンの使用量・push の権利・ブランチ・レビューの
// 流れなど、run を進める agent だけが使う表は付与しない。
// workspaces・statuses・labels・teams・milestones は、行を FOR SHARE で押さえるためだけに lockOnly(updated_at の列だけの UPDATE)を
// 付ける。outbox の SELECT は INSERT の RETURNING seq のため。
// UPDATE は経路が書く列だけに絞る: projects は採番の next_task_number、oauth_connections は last_used_at、oauth_codes と
// oauth_tokens は used_at(どれも GORM が updated_at を足さない)。oauth_connections.user_id や projects.visibility などは
// 書けない(書ければ接続を別の利用者に付け替えられる)。tasks は TaskRepository.Save が書く列(taskSaveColumns)だけで、
// プロジェクト・ワークスペース・番号・作成者は書けない。agent_runs は保存(Save)が多くの列を書くので表全体に付ける。
// 表の名前は TableName から引く(書き間違いを防ぐ)。
var mcpGrants = []tableGrant{
	{Table: agentRunInputRow{}.TableName(), Privileges: "SELECT, INSERT"},
	{Table: agentRunQuestionRow{}.TableName(), Privileges: "SELECT"},
	{Table: agentRunToolResultRow{}.TableName(), Privileges: "INSERT"},
	{Table: agentRunRow{}.TableName(), Privileges: "SELECT, INSERT, UPDATE"},
	{Table: agentSettingsRow{}.TableName(), Privileges: "SELECT"},
	{Table: agentRow{}.TableName(), Privileges: "SELECT"},
	{Table: commentRow{}.TableName(), Privileges: "SELECT, INSERT"},
	{Table: commitCheckRow{}.TableName(), Privileges: "SELECT"},
	{Table: labelRow{}.TableName(), Privileges: "SELECT, " + lockOnly},
	{Table: milestoneRow{}.TableName(), Privileges: "SELECT, " + lockOnly},
	{Table: notificationRow{}.TableName(), Privileges: "INSERT"},
	{Table: oauthClientRow{}.TableName(), Privileges: "SELECT, INSERT"},
	{Table: oauthCodeRow{}.TableName(), Privileges: "SELECT, UPDATE (used_at), DELETE"},
	{Table: oauthConnectionRow{}.TableName(), Privileges: "SELECT, UPDATE (last_used_at), DELETE"},
	{Table: oauthRequestRow{}.TableName(), Privileges: "INSERT"},
	{Table: oauthTokenRow{}.TableName(), Privileges: "SELECT, INSERT, UPDATE (used_at), DELETE"},
	{Table: outboxRow{}.TableName(), Privileges: "SELECT, INSERT"},
	{Table: projectParticipantRow{}.TableName(), Privileges: "SELECT"},
	{Table: projectPropertySelectionRow{}.TableName(), Privileges: "SELECT"},
	{Table: projectRow{}.TableName(), Privileges: "SELECT, UPDATE (next_task_number)"},
	{Table: propertyDefinitionRow{}.TableName(), Privileges: "SELECT"},
	{Table: pullRequestRow{}.TableName(), Privileges: "SELECT"},
	{Table: serviceAccountRow{}.TableName(), Privileges: "SELECT"},
	{Table: statusRow{}.TableName(), Privileges: "SELECT, " + lockOnly},
	{Table: taskActivityRow{}.TableName(), Privileges: "INSERT"},
	{Table: taskAliasRow{}.TableName(), Privileges: "SELECT"},
	{Table: taskAssigneeRow{}.TableName(), Privileges: "SELECT, INSERT, DELETE"},
	{Table: taskLabelRow{}.TableName(), Privileges: "SELECT, INSERT, DELETE"},
	{Table: taskPullRequestRow{}.TableName(), Privileges: "SELECT"},
	{Table: taskRelationRow{}.TableName(), Privileges: "SELECT"},
	{Table: taskSubscriptionRow{}.TableName(), Privileges: "SELECT, INSERT"},
	{Table: taskRow{}.TableName(), Privileges: "SELECT, INSERT, UPDATE (" + taskSaveColumns + ")"},
	{Table: teamMemberRow{}.TableName(), Privileges: "SELECT"},
	{Table: teamRow{}.TableName(), Privileges: "SELECT, " + lockOnly},
	{Table: userRow{}.TableName(), Privileges: "SELECT"},
	{Table: workspaceMemberRow{}.TableName(), Privileges: "SELECT"},
	{Table: workspaceRow{}.TableName(), Privileges: "SELECT, " + lockOnly},
}

// applyMCPGrants は MCPRole の権限を mcpGrants のとおりに揃える。migrate が advisory lock の中で流す。
func applyMCPGrants(conn *gorm.DB) error {
	return applyGrants(conn, MCPRole, mcpGrants)
}

// ApplyMCPGrantsForTest は migrate の外から付与だけを流す。テストで、ロールを作った後に揃えるためのもの。
func ApplyMCPGrantsForTest(gdb *gorm.DB) error {
	return applyMCPGrants(gdb)
}

// applyGrants は role の public の権限を grants のとおりに揃える。public の全テーブル・シーケンスとスキーマの CREATE から
// role の権限を外してから、スキーマの USAGE と grants を付与し、INSERT を付与したテーブルのシーケンス(serial・identity の
// 列)に USAGE を付ける。1 つのトランザクションで流すので、揃える途中の権限が他の接続から見えることはない。role が無ければ
// (ローカル・テスト)何もせずログに残す。
func applyGrants(conn *gorm.DB, role string, grants []tableGrant) error {
	var exists bool
	if err := conn.Raw("SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = ?)", role).Scan(&exists).Error; err != nil {
		return fmt.Errorf("find role %s: %w", role, err)
	}
	if !exists {
		slog.Info("skip db grants: role not found", "role", role)
		return nil
	}
	r := quoteIdent(role)
	return conn.Transaction(func(tx *gorm.DB) error {
		stmts := []string{
			"REVOKE ALL ON ALL TABLES IN SCHEMA public FROM " + r,
			"REVOKE ALL ON ALL SEQUENCES IN SCHEMA public FROM " + r,
			// public の所有者は DB の所有者なので CREATE は付いていないが、DDL を持たないことを明示する。PUBLIC からも外す
			// (PG 15 以降の既定と同じ)。
			"REVOKE CREATE ON SCHEMA public FROM " + r,
			"REVOKE CREATE ON SCHEMA public FROM PUBLIC",
			"GRANT USAGE ON SCHEMA public TO " + r,
		}
		var inserted []string
		for _, g := range grants {
			stmts = append(stmts, "GRANT "+g.Privileges+" ON "+quoteIdent(g.Table)+" TO "+r)
			if strings.Contains(g.Privileges, "INSERT") {
				inserted = append(inserted, g.Table)
			}
		}
		for _, s := range stmts {
			if err := tx.Exec(s).Error; err != nil {
				return fmt.Errorf("grant to %s: %w", role, err)
			}
		}
		if err := grantSequences(tx, r, inserted); err != nil {
			return err
		}
		// public の持ち主が migrate のロールでない(pg_upgrade で上げたクラスタなど)と REVOKE は効かず、ほかのロールの継承でも
		// CREATE が残る。ここで失敗にすると server・worker・agent まで起動しなくなるので、ログに残すだけにする。mcp は起動時に
		// RequireNoSchemaCreate で止まる。
		canCreate, err := hasSchemaCreate(tx, role)
		if err != nil {
			return err
		}
		if canCreate {
			slog.Warn("db role still has CREATE on schema public; run as the owner of schema public: "+
				"REVOKE CREATE ON SCHEMA public FROM PUBLIC; REVOKE CREATE ON SCHEMA public FROM "+r+
				"; and revoke CREATE from any role it inherits", "role", role)
		}
		return nil
	})
}

// RequireNoSchemaCreate は接続しているロール(current_user)が public スキーマの CREATE を持っていればエラーを返す。mcp モードが
// 起動時に呼び、DDL を持つロールで動かないようにする(止まるのは mcp だけ)。
func RequireNoSchemaCreate(gdb *gorm.DB) error {
	var user string
	if err := gdb.Raw("SELECT current_user").Scan(&user).Error; err != nil {
		return fmt.Errorf("find current user: %w", err)
	}
	canCreate, err := hasSchemaCreate(gdb, user)
	if err != nil {
		return err
	}
	if canCreate {
		return fmt.Errorf("db role %s has CREATE on schema public; the mcp mode must not have DDL privileges", user)
	}
	return nil
}

// hasSchemaCreate は role が public スキーマの CREATE を(継承も含めて)持つかを返す。
func hasSchemaCreate(conn *gorm.DB, role string) (bool, error) {
	var ok bool
	if err := conn.Raw("SELECT has_schema_privilege(?, 'public', 'CREATE')", role).Scan(&ok).Error; err != nil {
		return false, fmt.Errorf("check schema privilege of %s: %w", role, err)
	}
	return ok, nil
}

// grantSequences は tables の serial・identity の列のシーケンスに、role(引用済み)の USAGE を付ける。
func grantSequences(tx *gorm.DB, role string, tables []string) error {
	if len(tables) == 0 {
		return nil
	}
	// pg_get_serial_sequence は引用済みのスキーマ付きの名前を返す。
	var seqs []string
	if err := tx.Raw(`SELECT pg_get_serial_sequence(format('%I', table_name), column_name) FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name IN ? AND pg_get_serial_sequence(format('%I', table_name), column_name) IS NOT NULL`,
		tables).Scan(&seqs).Error; err != nil {
		return fmt.Errorf("find sequences: %w", err)
	}
	for _, s := range seqs {
		if err := tx.Exec("GRANT USAGE ON SEQUENCE " + s + " TO " + role).Error; err != nil {
			return fmt.Errorf("grant sequence %s to %s: %w", s, role, err)
		}
	}
	return nil
}

// quoteIdent は SQL の識別子を二重引用符で囲む。
func quoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}
