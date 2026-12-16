package db

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/domain/status"
)

// dataMigrationRow は実行済みのデータ移行 1 件。
type dataMigrationRow struct {
	Name      string    `gorm:"type:text;primaryKey"`
	AppliedAt time.Time `gorm:"not null"`
}

func (dataMigrationRow) TableName() string { return "data_migrations" }

// dataMigrations は起動時に 1 回だけ流すデータ移行。登録の順に流す。
var dataMigrations = []struct {
	name string
	run  func(tx *gorm.DB) error
}{
	{"2026-12-status-categories", upgradeStatusCategories},
	{"2026-12-agent-api-key", dropAgentAPIKey},
	{"2026-12-agent-runs-active-waiting-ci", rebuildActiveRunIndex},
	{"2026-12-project-context", dropProjectContext},
	{"2026-12-agent-runs-active-waiting-reply", rebuildActiveRunIndex},
}

// runDataMigrations は data_migrations に記録の無い移行を 1 つのトランザクションで流し、同じトランザクションで記録する。
// migrate の advisory lock の内側で、AutoMigrate の後に呼ぶ。
func runDataMigrations(conn *gorm.DB) error {
	return conn.Transaction(func(tx *gorm.DB) error {
		for _, m := range dataMigrations {
			var n int64
			if err := tx.Model(&dataMigrationRow{}).Where("name = ?", m.name).Count(&n).Error; err != nil {
				return fmt.Errorf("find data migration %s: %w", m.name, err)
			}
			if n > 0 {
				continue
			}
			if err := m.run(tx); err != nil {
				return fmt.Errorf("data migration %s: %w", m.name, err)
			}
			if err := tx.Create(&dataMigrationRow{Name: m.name, AppliedAt: time.Now()}).Error; err != nil {
				return fmt.Errorf("record data migration %s: %w", m.name, err)
			}
		}
		return nil
	})
}

// dropAgentAPIKey は agents の api_key の列を消す。エージェントは WIF で認証するのでキーを持たない。AutoMigrate は
// 列を消さないので、ここで消さないと NOT NULL の列が残ってエージェントを作れない。
func dropAgentAPIKey(tx *gorm.DB) error {
	if err := tx.Exec("ALTER TABLE agents DROP COLUMN IF EXISTS api_key").Error; err != nil {
		return fmt.Errorf("drop agents.api_key: %w", err)
	}
	return nil
}

// rebuildActiveRunIndex は索引 idx_agent_runs_active を、CI 待ちも含む今の条件(activeRunStates)で作り直す。AutoMigrate は
// 名前の同じ索引の条件を書き換えないので、既存の DB では古い条件(待機・実行中)のまま残り、新しい ON CONFLICT の条件と
// 合わなくなる。
func rebuildActiveRunIndex(tx *gorm.DB) error {
	if err := tx.Exec("DROP INDEX IF EXISTS idx_agent_runs_active").Error; err != nil {
		return fmt.Errorf("drop idx_agent_runs_active: %w", err)
	}
	err := tx.Exec("CREATE UNIQUE INDEX idx_agent_runs_active ON agent_runs (task_id, agent_id) WHERE " + activeRunStates).Error
	if err != nil {
		return fmt.Errorf("create idx_agent_runs_active: %w", err)
	}
	return nil
}

// dropProjectContext は projects の context の列を消す。プロジェクトのコンテキストは読み手が無いので消した。
// AutoMigrate は列を消さないので、ここで消さないと NOT NULL の列が残ってプロジェクトを作れない。
func dropProjectContext(tx *gorm.DB) error {
	if err := tx.Exec("ALTER TABLE projects DROP COLUMN IF EXISTS context").Error; err != nil {
		return fmt.Errorf("drop projects.context: %w", err)
	}
	return nil
}

// dropGitHubAppWorkspaceIndex は github_apps の、ワークスペースごとに 1 件の古い一意の索引を消す。今は用途ごとに 1 件で、
// 新しい索引(idx_github_apps_workspace_purpose)は AutoMigrate が作る。AutoMigrate は古い索引を消さないので、ここで
// 消さないとレビュー用の App を足せない。今ある行の用途は、列の既定値で実装用になる。
// 1 回だけのデータ移行にせず、migrate が毎回呼ぶ。移行の後に古い版(0.0.13 まで)が起動すると、その AutoMigrate が古い
// 索引を作り直すため。
func dropGitHubAppWorkspaceIndex(conn *gorm.DB) error {
	if err := conn.Exec("DROP INDEX IF EXISTS idx_github_apps_workspace").Error; err != nil {
		return fmt.Errorf("drop idx_github_apps_workspace: %w", err)
	}
	return nil
}

// upgradeStatusCategories は全ワークスペースのステータスを status.UpgradeCategories で今の分類の体系にする。
// 既存の行は ID を変えずに名前・色・分類・並び順を書き換え、足されたステータスは挿入する。
// UpgradeCategories は名前を入れ替えない(改名先・追加の名前は空いているものだけ)ので、1 行ずつ更新しても
// (workspace_id, name) の一意制約に途中で当たらない。
func upgradeStatusCategories(tx *gorm.DB) error {
	var rows []statusRow
	if err := tx.Order("workspace_id, position, id").Find(&rows).Error; err != nil {
		return fmt.Errorf("list statuses: %w", err)
	}
	for start := 0; start < len(rows); {
		end := start
		for end < len(rows) && rows[end].WorkspaceID == rows[start].WorkspaceID {
			end++
		}
		if err := upgradeWorkspaceStatuses(tx, rows[start:end]); err != nil {
			return err
		}
		start = end
	}
	return nil
}

// upgradeWorkspaceStatuses は 1 つのワークスペースのステータスの行を移行する。変わらない行には触れない。
func upgradeWorkspaceStatuses(tx *gorm.DB, rows []statusRow) error {
	existing := make(map[uuid.UUID]statusRow, len(rows))
	set := status.Set{Statuses: make([]status.Status, 0, len(rows))}
	for _, row := range rows {
		s, err := row.toDomain()
		if err != nil {
			return err
		}
		existing[row.ID] = row
		set.Statuses = append(set.Statuses, s)
	}
	for _, s := range status.UpgradeCategories(set).Statuses {
		next := toStatusRow(s)
		old, ok := existing[next.ID]
		if !ok {
			if err := tx.Create(&next).Error; err != nil {
				return fmt.Errorf("insert status %s: %w", next.ID, err)
			}
			continue
		}
		if old.Name == next.Name && old.Color == next.Color && old.Category == next.Category && old.Position == next.Position {
			continue
		}
		err := tx.Model(&statusRow{}).Where("id = ?", next.ID).Updates(map[string]any{
			"name": next.Name, "color": next.Color, "category": next.Category, "position": next.Position, "updated_at": time.Now(),
		}).Error
		if err != nil {
			return fmt.Errorf("update status %s: %w", next.ID, err)
		}
	}
	return nil
}
