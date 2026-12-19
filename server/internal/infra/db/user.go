package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
)

type userRow struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey"`
	AuthSubject string    `gorm:"not null;uniqueIndex"`
	// email は確認済みのものだけを引くので、部分インデックスにする。
	Email         *string `gorm:"index:idx_users_verified_email,where:email_verified"`
	EmailVerified bool    `gorm:"not null;default:false"`
	DisplayName   string  `gorm:"not null"`
	SystemAdmin   bool    `gorm:"not null;default:false"`
	// service_account は作るときだけ書く(Save の上書きの列に入れない)。
	ServiceAccount bool `gorm:"not null;default:false"`
	// DisabledAt は無効にした日時。NULL なら有効。
	DisabledAt *time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

func (userRow) TableName() string { return "users" }

func toUserRow(u user.User) userRow {
	row := userRow{
		ID:             uuid.UUID(u.ID),
		AuthSubject:    u.Subject.String(),
		EmailVerified:  u.Profile.EmailVerified,
		DisplayName:    u.Profile.DisplayName.String(),
		SystemAdmin:    u.SystemAdmin,
		ServiceAccount: u.ServiceAccount,
	}
	if u.Profile.HasEmail {
		e := u.Profile.Email.String()
		row.Email = &e
	}
	if u.Disabled() {
		at := u.DisabledAt
		row.DisabledAt = &at
	}
	return row
}

func (row userRow) toDomain() (user.User, error) {
	subject, err := user.NewAuthSubject(row.AuthSubject)
	if err != nil {
		return user.User{}, fmt.Errorf("corrupt user %s: %v", row.ID, err)
	}
	name, err := user.NewDisplayName(row.DisplayName)
	if err != nil {
		return user.User{}, fmt.Errorf("corrupt user %s: %v", row.ID, err)
	}
	p := user.Profile{DisplayName: name, EmailVerified: row.EmailVerified}
	if row.Email != nil {
		e, err := user.NewEmail(*row.Email)
		if err != nil {
			return user.User{}, fmt.Errorf("corrupt user %s: %v", row.ID, err)
		}
		p.Email, p.HasEmail = e, true
	}
	u := user.User{ID: user.ID(row.ID), Subject: subject, Profile: p, SystemAdmin: row.SystemAdmin, ServiceAccount: row.ServiceAccount}
	if row.DisabledAt != nil {
		u.DisabledAt = *row.DisabledAt
	}
	return u, nil
}

type UserRepository struct{ DB *gorm.DB }

func NewUserRepository(db *gorm.DB) *UserRepository {
	return &UserRepository{DB: db}
}

func (r *UserRepository) FindBySubject(ctx context.Context, sub user.AuthSubject) (user.User, error) {
	return r.findOne(conn(ctx, r.DB).Where("auth_subject = ?", sub.String()))
}

// FindBySubjectForUpdate は行を FOR UPDATE で読む。トランザクションの中で呼ぶ。
func (r *UserRepository) FindBySubjectForUpdate(ctx context.Context, sub user.AuthSubject) (user.User, error) {
	return r.findOne(conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}).Where("auth_subject = ?", sub.String()))
}

// FindByIDForShare は行を FOR SHARE で読む。トランザクションの中で呼ぶ(MCP の承認が、無効化と直列にするため)。
func (r *UserRepository) FindByIDForShare(ctx context.Context, id user.ID) (user.User, error) {
	return r.findOne(conn(ctx, r.DB).Clauses(clause.Locking{Strength: "SHARE"}).Where("id = ?", uuid.UUID(id)))
}

func (r *UserRepository) FindByID(ctx context.Context, id user.ID) (user.User, error) {
	return r.findOne(conn(ctx, r.DB).Where("id = ?", uuid.UUID(id)))
}

// FindByVerifiedEmail は確認済みで同じアドレスの利用者のうち、最後に更新された人を返す。
func (r *UserRepository) FindByVerifiedEmail(ctx context.Context, email user.Email) (user.User, error) {
	return r.findOne(conn(ctx, r.DB).
		Where("email = ? AND email_verified", email.String()).
		Order("updated_at DESC, id DESC"))
}

func (r *UserRepository) findOne(q *gorm.DB) (user.User, error) {
	var row userRow
	if err := q.Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return user.User{}, fmt.Errorf("%w: user", domain.ErrNotFound)
		}
		return user.User{}, fmt.Errorf("find user: %w", err)
	}
	return row.toDomain()
}

// Save は ID が同じ行を上書きし、無ければ作る。別の ID が同じ subject を持っていれば domain.ErrConflict。
// サービスアカウントの印は作るときだけ書き、上書きしない。
func (r *UserRepository) Save(ctx context.Context, u user.User) error {
	row := toUserRow(u)
	err := conn(ctx, r.DB).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"email", "email_verified", "display_name", "system_admin", "disabled_at", "updated_at"}),
	}).Create(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return fmt.Errorf("%w: user already registered", domain.ErrConflict)
		}
		return fmt.Errorf("save user: %w", err)
	}
	return nil
}

// CreateIfSubjectAbsent は u を足し、同じ auth_subject の行がすでにあれば何もしない(ON CONFLICT DO NOTHING)。
// 足したかどうかを返す。同時に足しに来た後の方は、先の方のコミットを待ってから false を返す。
func (r *UserRepository) CreateIfSubjectAbsent(ctx context.Context, u user.User) (bool, error) {
	row := toUserRow(u)
	res := conn(ctx, r.DB).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "auth_subject"}},
		DoNothing: true,
	}).Create(&row)
	if res.Error != nil {
		return false, fmt.Errorf("create user: %w", res.Error)
	}
	return res.RowsAffected > 0, nil
}

func (r *UserRepository) CountSystemAdmins(ctx context.Context) (int, error) {
	var n int64
	if err := conn(ctx, r.DB).Model(&userRow{}).Where("system_admin").Count(&n).Error; err != nil {
		return 0, fmt.Errorf("count system admins: %w", err)
	}
	return int(n), nil
}

func (r *UserRepository) ListSystemAdmins(ctx context.Context) ([]user.User, error) {
	return r.listAdmins(conn(ctx, r.DB))
}

// LockSystemAdmins はシステム管理者の行を FOR UPDATE で読む。トランザクションの中で呼ぶ。
func (r *UserRepository) LockSystemAdmins(ctx context.Context) ([]user.User, error) {
	return r.listAdmins(conn(ctx, r.DB).Clauses(clause.Locking{Strength: "UPDATE"}))
}

// ListDisabled は無効の利用者を無効にした順に返す。
func (r *UserRepository) ListDisabled(ctx context.Context) ([]user.User, error) {
	var rows []userRow
	if err := conn(ctx, r.DB).Where("disabled_at IS NOT NULL").Order("disabled_at, id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list disabled users: %w", err)
	}
	return toUsers(rows)
}

func (r *UserRepository) listAdmins(q *gorm.DB) ([]user.User, error) {
	var rows []userRow
	if err := q.Where("system_admin").Order("created_at, id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list system admins: %w", err)
	}
	return toUsers(rows)
}

func toUsers(rows []userRow) ([]user.User, error) {
	out := make([]user.User, 0, len(rows))
	for _, row := range rows {
		u, err := row.toDomain()
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, nil
}
