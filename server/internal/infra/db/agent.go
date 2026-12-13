package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/agent"
	"github.com/kukv/relaydesk/server/internal/domain/principal"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// agentRow はエージェント 1 件。名前はワークスペースの中で一意。api_key は封をした値で、平文は置かない。
type agentRow struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey"`
	WorkspaceID  uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_agents_workspace_name,priority:1"`
	Name         string    `gorm:"type:text;not null;uniqueIndex:idx_agents_workspace_name,priority:2"`
	DisplayName  string    `gorm:"type:text;not null"`
	Model        string    `gorm:"type:text;not null"`
	Instructions string    `gorm:"type:text;not null;default:''"`
	APIKey       []byte    `gorm:"column:api_key;type:bytea;not null"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func (agentRow) TableName() string { return "agents" }

// agentColumns は API キーの列を読まないための選択列。
var agentColumns = []string{"id", "workspace_id", "name", "display_name", "model", "instructions", "created_at"}

func (row agentRow) toDomain() (agent.Agent, error) {
	name, err := agent.NewName(row.Name)
	if err != nil {
		return agent.Agent{}, fmt.Errorf("corrupt agent %s: %v", row.ID, err)
	}
	display, err := user.NewDisplayName(row.DisplayName)
	if err != nil {
		return agent.Agent{}, fmt.Errorf("corrupt agent %s: %v", row.ID, err)
	}
	model, err := agent.ParseModel(row.Model)
	if err != nil {
		return agent.Agent{}, fmt.Errorf("corrupt agent %s: %v", row.ID, err)
	}
	instructions, err := agent.NewInstructions(row.Instructions)
	if err != nil {
		return agent.Agent{}, fmt.Errorf("corrupt agent %s: %v", row.ID, err)
	}
	return agent.Agent{
		ID: agent.ID(row.ID), WorkspaceID: workspace.ID(row.WorkspaceID), Name: name, DisplayName: display,
		Model: model, Instructions: instructions,
		KeyConfigured: true, // api_key は NOT NULL なので、行があればキーがある。
		CreatedAt:     row.CreatedAt,
	}, nil
}

type AgentRepository struct{ DB *gorm.DB }

func NewAgentRepository(db *gorm.DB) *AgentRepository {
	return &AgentRepository{DB: db}
}

// Create は agents の行と、役割 member の workspace_members の行を足す。トランザクションの中で呼ぶ。
func (r *AgentRepository) Create(ctx context.Context, a agent.Agent, sealedKey []byte) error {
	c := conn(ctx, r.DB)
	row := agentRow{
		ID: uuid.UUID(a.ID), WorkspaceID: uuid.UUID(a.WorkspaceID), Name: string(a.Name), DisplayName: a.DisplayName.String(),
		Model: string(a.Model), Instructions: string(a.Instructions), APIKey: sealedKey,
	}
	if err := c.Create(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return fmt.Errorf("%w: agent name already exists", domain.ErrConflict)
		}
		return fmt.Errorf("create agent: %w", err)
	}
	member := workspaceMemberRow{
		WorkspaceID: row.WorkspaceID, PrincipalKind: string(principal.KindAgent), PrincipalID: row.ID, Role: string(access.RoleMember),
	}
	if err := c.Create(&member).Error; err != nil {
		return fmt.Errorf("create agent member: %w", err)
	}
	return nil
}

// Update は表示名・モデル・指示文を更新する。名前は変えない。sealedKey が nil ならキーを変えない。
func (r *AgentRepository) Update(ctx context.Context, a agent.Agent, sealedKey []byte) error {
	values := map[string]any{
		"display_name": a.DisplayName.String(), "model": string(a.Model), "instructions": string(a.Instructions), "updated_at": time.Now(),
	}
	if sealedKey != nil {
		values["api_key"] = sealedKey
	}
	res := conn(ctx, r.DB).Model(&agentRow{}).
		Where("id = ? AND workspace_id = ?", uuid.UUID(a.ID), uuid.UUID(a.WorkspaceID)).Updates(values)
	if res.Error != nil {
		return fmt.Errorf("update agent: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: agent", domain.ErrNotFound)
	}
	return nil
}

// Delete は agents の行と、そのメンバーの行を消す。サービスのトランザクションの中で呼び、続けてメンバーを外したときの処理を流す。
func (r *AgentRepository) Delete(ctx context.Context, ws workspace.ID, id agent.ID) error {
	c := conn(ctx, r.DB)
	res := c.Where("id = ? AND workspace_id = ?", uuid.UUID(id), uuid.UUID(ws)).Delete(&agentRow{})
	if res.Error != nil {
		return fmt.Errorf("delete agent: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: agent", domain.ErrNotFound)
	}
	err := c.Where("workspace_id = ? AND principal_kind = ? AND principal_id = ?", uuid.UUID(ws), string(principal.KindAgent), uuid.UUID(id)).
		Delete(&workspaceMemberRow{}).Error
	if err != nil {
		return fmt.Errorf("delete agent member: %w", err)
	}
	return nil
}

func (r *AgentRepository) Find(ctx context.Context, ws workspace.ID, id agent.ID) (agent.Agent, error) {
	var row agentRow
	err := conn(ctx, r.DB).Select(agentColumns).
		Where("id = ? AND workspace_id = ?", uuid.UUID(id), uuid.UUID(ws)).Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return agent.Agent{}, fmt.Errorf("%w: agent", domain.ErrNotFound)
		}
		return agent.Agent{}, fmt.Errorf("find agent: %w", err)
	}
	return row.toDomain()
}

// Exists は id がワークスペース ws のエージェントかを返す。プロジェクトの参加者に足すときの存在の確認に使う。
// 行はロックしない。呼び出し側はワークスペースの行を FOR SHARE で押さえており、エージェントの削除(ワークスペースの
// 行を FOR UPDATE)と直列になる。
func (r *AgentRepository) Exists(ctx context.Context, ws workspace.ID, id uuid.UUID) (bool, error) {
	var n int64
	err := conn(ctx, r.DB).Model(&agentRow{}).Where("id = ? AND workspace_id = ?", id, uuid.UUID(ws)).Limit(1).Count(&n).Error
	if err != nil {
		return false, fmt.Errorf("find agent: %w", err)
	}
	return n > 0, nil
}

// List はワークスペースのエージェントを作成順に返す。
func (r *AgentRepository) List(ctx context.Context, ws workspace.ID) ([]agent.Agent, error) {
	var rows []agentRow
	err := conn(ctx, r.DB).Select(agentColumns).Where("workspace_id = ?", uuid.UUID(ws)).Order("created_at, id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	out := make([]agent.Agent, 0, len(rows))
	for _, row := range rows {
		a, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// SealedKey は封をした API キーを返す。開くのは呼び出し側(agent の ID を AAD にする)。
func (r *AgentRepository) SealedKey(ctx context.Context, ws workspace.ID, id agent.ID) ([]byte, error) {
	var row agentRow
	err := conn(ctx, r.DB).Select("api_key").
		Where("id = ? AND workspace_id = ?", uuid.UUID(id), uuid.UUID(ws)).Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w: agent", domain.ErrNotFound)
		}
		return nil, fmt.Errorf("find agent key: %w", err)
	}
	return row.APIKey, nil
}
