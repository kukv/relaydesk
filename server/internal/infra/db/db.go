// Package db は GORM による永続化の実装。
package db

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/kukv/relaydesk/server/internal/app"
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

// migrate は advisory lock を取ってから AutoMigrate し、続けてデータ移行(runDataMigrations)を流す。複数 Pod が同時に起動しても 1 つずつ実行される。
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
		if err := dropLegacyGitHubTables(conn); err != nil {
			return err
		}
		// 各タスクが自分の xxxRow をここに足す。
		if err := conn.AutoMigrate(&userRow{}, &workspaceRow{}, &workspaceMemberRow{}, &invitationRow{}, &teamRow{}, &teamMemberRow{}, &statusRow{}, &labelRow{}, &projectRow{}, &projectParticipantRow{}, &milestoneRow{}, &propertyDefinitionRow{}, &projectPropertySelectionRow{}, &taskRow{}, &taskLabelRow{}, &taskAssigneeRow{}, &taskActivityRow{}, &taskRelationRow{}, &taskAliasRow{}, &commentRow{}, &taskSubscriptionRow{}, &notificationRow{}, &attachmentRow{}, &outboxRow{}, &ruleRow{}, &ruleRunRow{}, &ruleSeedRow{}, &ruleProcessedRow{}, &githubInstallationRow{}, &githubRepositoryRow{}, &projectRepositoryRow{}, &pullRequestRow{}, &pullRequestReviewRow{}, &commitCheckRow{}, &taskPullRequestRow{}, &taskPullRequestUnlinkRow{}, &githubDeliveryRow{}, &githubAppRow{}, &githubAppIntentRow{}, &dataMigrationRow{}); err != nil {
			return err
		}
		return runDataMigrations(conn)
	})
}

// legacyGitHubMarkers は 2-B の DB の目印の表。もう作らない表なので、残っていれば 2-B の DB で、掃除は 1 回だけ起きる。
var legacyGitHubMarkers = []string{"github_install_intents"}

// legacyGitHubTables は 2-B の GitHub 連携の表。App の表(github_apps・github_app_intents)は入れない。目印の表は
// 最後に消す(途中で失敗しても、次の起動で掃除をやり直すため)。
var legacyGitHubTables = []string{
	"github_installations", "github_repositories", "project_repositories", "pull_requests", "pull_request_reviews",
	"commit_checks", "task_pull_requests", "task_pull_request_unlinks", "github_deliveries", "github_install_intents",
}

// dropLegacyGitHubTables は、目印の表が残っていれば、2-B の GitHub の表を消す(続く AutoMigrate が新しい形で作り直す)。
// 2-B の表は本番に無く、消えるのはローカルの確認用のデータだけ。
func dropLegacyGitHubTables(conn *gorm.DB) error {
	legacy := false
	for _, m := range legacyGitHubMarkers {
		if conn.Migrator().HasTable(m) {
			legacy = true
		}
	}
	if !legacy {
		return nil
	}
	slog.Warn("drop legacy github tables", "tables", legacyGitHubTables)
	for _, t := range legacyGitHubTables {
		if err := conn.Exec(`DROP TABLE IF EXISTS "` + t + `"`).Error; err != nil {
			return fmt.Errorf("drop legacy table %s: %w", t, err)
		}
	}
	return nil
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

// maxTxAttempts はデッドロックと直列化の失敗のときに、トランザクションを試す回数の上限(初回を含む)。
const maxTxAttempts = 3

// InTx は ctx にトランザクションが載っていれば新しく開かず、それに参加して fn を呼ぶ。
// 一番外側では、デッドロック(40P01)と直列化の失敗(40001)のときに、合わせて maxTxAttempts 回まで fn を
// 呼び直す。app.AfterCommit で登録した処理は、コミットに成功した試行の分だけを登録順に呼ぶ。
func (t Tx) InTx(ctx context.Context, fn func(context.Context) error) error {
	if _, ok := ctx.Value(txKey{}).(*gorm.DB); ok {
		return fn(ctx)
	}
	for attempt := 1; ; attempt++ {
		actx, runAfterCommit := app.WithAfterCommit(ctx)
		err := t.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return fn(context.WithValue(actx, txKey{}, tx))
		})
		if err == nil {
			runAfterCommit()
			return nil
		}
		if attempt == maxTxAttempts || ctx.Err() != nil || !retryable(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(attempt) * 20 * time.Millisecond):
		}
	}
}

// InSavepoint は ctx のトランザクションの中で SAVEPOINT を置いて fn を呼ぶ(apprule.SavepointRunner)。fn がエラーを
// 返したら SAVEPOINT まで巻き戻してそのエラーを返す。SQL のエラーで中断したトランザクションも、巻き戻せば続けられる。
// fn の中で app.AfterCommit に登録した処理は、fn が成功したときだけ外側のコミットの後に回す。
func (t Tx) InSavepoint(ctx context.Context, fn func(context.Context) error) error {
	tx, ok := ctx.Value(txKey{}).(*gorm.DB)
	if !ok {
		return errors.New("savepoint outside a transaction")
	}
	sctx, runAfterCommit := app.WithAfterCommit(ctx)
	// トランザクションの中の Transaction は、GORM が SAVEPOINT と ROLLBACK TO SAVEPOINT にする。
	if err := tx.WithContext(ctx).Transaction(func(sp *gorm.DB) error {
		return fn(context.WithValue(sctx, txKey{}, sp))
	}); err != nil {
		return err
	}
	app.AfterCommit(ctx, runAfterCommit)
	return nil
}

// retryable は err がトランザクションをやり直せば通りうるもの(デッドロック・直列化の失敗)かを返す。
func retryable(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (pgErr.Code == "40P01" || pgErr.Code == "40001")
}

// conn は ctx 内のトランザクションを優先し、なければ base を返す。
func conn(ctx context.Context, base *gorm.DB) *gorm.DB {
	if tx, ok := ctx.Value(txKey{}).(*gorm.DB); ok {
		return tx.WithContext(ctx)
	}
	return base.WithContext(ctx)
}
