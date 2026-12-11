package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	appworkspace "github.com/kukv/relaydesk/server/internal/app/workspace"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// invitationRow は招待 1 件。email は正規化済み(ASCII の小文字)で保存する。
// 同じワークスペース・同じメールアドレス宛ての未処理の招待は、部分一意インデックスで 1 件に限る。
type invitationRow struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey"`
	WorkspaceID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_invitations_pending,where:status = 'pending'"`
	Email       string    `gorm:"type:text;not null;uniqueIndex:idx_invitations_pending,where:status = 'pending';index:idx_invitations_email"`
	InvitedBy   uuid.UUID `gorm:"type:uuid;not null"`
	ExpiresAt   time.Time `gorm:"not null"`
	Status      string    `gorm:"type:text;not null"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (invitationRow) TableName() string { return "invitations" }

func (row invitationRow) toDomain() (workspace.Invitation, error) {
	email, err := user.NewEmail(row.Email)
	if err != nil {
		return workspace.Invitation{}, fmt.Errorf("corrupt invitation %s: %v", row.ID, err)
	}
	status, err := workspace.ParseInvitationStatus(row.Status)
	if err != nil {
		return workspace.Invitation{}, fmt.Errorf("corrupt invitation %s: %v", row.ID, err)
	}
	return workspace.Invitation{
		ID:          workspace.InvitationID(row.ID),
		WorkspaceID: workspace.ID(row.WorkspaceID),
		Email:       email,
		InvitedBy:   user.ID(row.InvitedBy),
		ExpiresAt:   row.ExpiresAt.UTC(),
		Status:      status,
	}, nil
}

// CreateInvitation は ON CONFLICT DO NOTHING で重複を判定する。一意制約違反を起こすと PostgreSQL が
// トランザクションを中断させるため。
func (r *WorkspaceRepository) CreateInvitation(ctx context.Context, inv workspace.Invitation) error {
	row := invitationRow{
		ID:          uuid.UUID(inv.ID),
		WorkspaceID: uuid.UUID(inv.WorkspaceID),
		Email:       inv.Email.String(),
		InvitedBy:   uuid.UUID(inv.InvitedBy),
		ExpiresAt:   inv.ExpiresAt,
		Status:      string(inv.Status),
	}
	res := conn(ctx, r.DB).Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	if res.Error != nil {
		return fmt.Errorf("create invitation: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: pending invitation already exists", domain.ErrConflict)
	}
	return nil
}

func (r *WorkspaceRepository) SaveInvitation(ctx context.Context, inv workspace.Invitation) error {
	res := conn(ctx, r.DB).Model(&invitationRow{}).Where("id = ?", uuid.UUID(inv.ID)).
		Updates(map[string]any{"status": string(inv.Status), "expires_at": inv.ExpiresAt, "updated_at": time.Now()})
	if res.Error != nil {
		if errors.Is(res.Error, gorm.ErrDuplicatedKey) {
			return fmt.Errorf("%w: pending invitation already exists", domain.ErrConflict)
		}
		return fmt.Errorf("save invitation: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: invitation", domain.ErrNotFound)
	}
	return nil
}

// FindInvitationForUpdate は scope のワークスペースに属する招待だけを FOR UPDATE で読む。トランザクションの中で呼ぶ。
func (r *WorkspaceRepository) FindInvitationForUpdate(ctx context.Context, scope access.WorkspaceScope, id workspace.InvitationID) (workspace.Invitation, error) {
	return r.findInvitation(conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND workspace_id = ?", uuid.UUID(id), scope.WorkspaceID()))
}

// FindInvitationForInviteeForUpdate はスコープを持たずに招待を FOR UPDATE で読む。本人の承認・辞退だけが使う
// (招待された人はまだメンバーではなくスコープを作れないため、メールアドレスの突き合わせはドメインが行う)。
// トランザクションの中で呼ぶ。
func (r *WorkspaceRepository) FindInvitationForInviteeForUpdate(ctx context.Context, id workspace.InvitationID) (workspace.Invitation, error) {
	return r.findInvitation(conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", uuid.UUID(id)))
}

func (r *WorkspaceRepository) findInvitation(q *gorm.DB) (workspace.Invitation, error) {
	var row invitationRow
	if err := q.Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return workspace.Invitation{}, fmt.Errorf("%w: invitation", domain.ErrNotFound)
		}
		return workspace.Invitation{}, fmt.Errorf("find invitation: %w", err)
	}
	return row.toDomain()
}

func (r *WorkspaceRepository) ListInvitations(ctx context.Context, scope access.WorkspaceScope) ([]workspace.Invitation, error) {
	var rows []invitationRow
	err := conn(ctx, r.DB).Where("workspace_id = ?", scope.WorkspaceID()).Order("created_at, id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list invitations: %w", err)
	}
	out := make([]workspace.Invitation, 0, len(rows))
	for _, row := range rows {
		inv, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, inv)
	}
	return out, nil
}

func (r *WorkspaceRepository) HasPendingInvitation(ctx context.Context, ws workspace.ID, email user.Email) (bool, error) {
	var n int64
	err := conn(ctx, r.DB).Model(&invitationRow{}).
		Where("workspace_id = ? AND email = ? AND status = ?", uuid.UUID(ws), email.String(), string(workspace.InvitationPending)).
		Count(&n).Error
	if err != nil {
		return false, fmt.Errorf("count pending invitations: %w", err)
	}
	return n > 0, nil
}

// ListPendingInvitationsFor は招待を読んだ後で、ワークスペース名を別の文でまとめて引く。
func (r *WorkspaceRepository) ListPendingInvitationsFor(ctx context.Context, email user.Email) ([]appworkspace.InvitationWithWorkspace, error) {
	var rows []invitationRow
	err := conn(ctx, r.DB).Where("email = ? AND status = ?", email.String(), string(workspace.InvitationPending)).
		Order("created_at, id").Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list pending invitations: %w", err)
	}
	out := make([]appworkspace.InvitationWithWorkspace, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.WorkspaceID)
	}
	var wsRows []workspaceRow
	if err := conn(ctx, r.DB).Where("id IN ?", ids).Find(&wsRows).Error; err != nil {
		return nil, fmt.Errorf("list invited workspaces: %w", err)
	}
	names := make(map[uuid.UUID]string, len(wsRows))
	for _, w := range wsRows {
		names[w.ID] = w.Name
	}
	for _, row := range rows {
		inv, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		raw, ok := names[row.WorkspaceID]
		if !ok {
			return nil, fmt.Errorf("corrupt invitation %s: workspace not found", row.ID)
		}
		name, err := workspace.NewName(raw)
		if err != nil {
			return nil, fmt.Errorf("corrupt workspace %s: %v", row.WorkspaceID, err)
		}
		out = append(out, appworkspace.InvitationWithWorkspace{Invitation: inv, WorkspaceName: name})
	}
	return out, nil
}
