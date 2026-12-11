// Package db は GORM による永続化の実装。
package db

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// migrateLockKey は AutoMigrate を直列化する advisory lock のキー("relaydsk")。
const migrateLockKey int64 = 0x72656c617964736b

// Open は DB に接続し、AutoMigrate を実行する。
func Open(dsn string) (*gorm.DB, error) {
	gdb, err := gorm.Open(postgres.Open(dsn), &gorm.Config{TranslateError: true, Logger: newLogger(slog.Default())})
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if err := migrate(gdb); err != nil {
		return nil, fmt.Errorf("auto migrate: %w", err)
	}
	return gdb, nil
}

// migrate は advisory lock を取ってから AutoMigrate する。複数 Pod が同時に起動しても 1 つずつ実行される。
// advisory lock はセッション単位なので、lock・migrate・unlock を 1 つの接続の上で行う。
func migrate(gdb *gorm.DB) error {
	return gdb.Connection(func(conn *gorm.DB) error {
		if err := conn.Exec("SELECT pg_advisory_lock(?)", migrateLockKey).Error; err != nil {
			return fmt.Errorf("lock: %w", err)
		}
		defer func() {
			if err := conn.Exec("SELECT pg_advisory_unlock(?)", migrateLockKey).Error; err != nil {
				slog.Error("unlock migrate", "error", err)
			}
		}()
		// 各タスクが自分の xxxRow をここに足す。
		return conn.AutoMigrate(&userRow{}, &workspaceRow{}, &workspaceMemberRow{}, &invitationRow{}, &teamRow{}, &teamMemberRow{}, &statusRow{}, &labelRow{}, &projectRow{}, &projectParticipantRow{}, &milestoneRow{}, &propertyDefinitionRow{}, &projectPropertySelectionRow{}, &taskRow{}, &taskLabelRow{}, &taskAssigneeRow{}, &taskActivityRow{}, &taskRelationRow{}, &taskAliasRow{})
	})
}

// newLogger は slog に JSON で出す GORM ロガーを返す。未登録ユーザの検索で毎回出る
// "record not found" は無視し、SQL のバインド値(auth_subject など)は記録しない。
func newLogger(l *slog.Logger) logger.Interface {
	return logger.NewSlogLogger(l, logger.Config{
		SlowThreshold:             200 * time.Millisecond,
		IgnoreRecordNotFoundError: true,
		ParameterizedQueries:      true,
		LogLevel:                  logger.Warn,
	})
}

type txKey struct{}

// Tx は app.TxRunner の実装。トランザクションを ctx に載せ、Repository が conn 経由で拾う。
type Tx struct{ DB *gorm.DB }

// InTx は ctx にトランザクションが載っていれば新しく開かず、それに参加して fn を呼ぶ。
func (t Tx) InTx(ctx context.Context, fn func(context.Context) error) error {
	if _, ok := ctx.Value(txKey{}).(*gorm.DB); ok {
		return fn(ctx)
	}
	return t.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(context.WithValue(ctx, txKey{}, tx))
	})
}

// conn は ctx 内のトランザクションを優先し、なければ base を返す。
func conn(ctx context.Context, base *gorm.DB) *gorm.DB {
	if tx, ok := ctx.Value(txKey{}).(*gorm.DB); ok {
		return tx.WithContext(ctx)
	}
	return base.WithContext(ctx)
}
