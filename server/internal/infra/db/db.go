// Package db は GORM による永続化の実装。
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/kukv/relaydesk/server/internal/app"
)

// migrateLockKey は AutoMigrate を直列化する advisory lock のキー("relaydsk")。
const migrateLockKey int64 = 0x72656c617964736b

// Option は Open の振る舞いを変える。
type Option func(*openOptions)

type openOptions struct {
	skipMigrate  bool
	maxOpenConns int
}

// WithMaxOpenConns は DB への接続の数の上限を n 本にする(n が 0 以下なら上限を掛けない)。上限に達すると、要求は空いた
// 接続を待つ。DB のロールごとの接続の上限(CNPG の connectionLimit)を、1 つのプロセスが使い切らないようにするためのもの。
func WithMaxOpenConns(n int) Option {
	return func(o *openOptions) { o.maxOpenConns = n }
}

// WithoutMigrate は migrate(AutoMigrate・古い表の掃除・データ移行)を流さずに接続する。DDL の権限を持たない
// mcp モードのためのもの。表は server の migrate が作る。
func WithoutMigrate() Option {
	return func(o *openOptions) { o.skipMigrate = true }
}

// Open は DB に接続し、AutoMigrate を実行する(WithoutMigrate なら実行しない)。
func Open(dsn string, opts ...Option) (*gorm.DB, error) {
	var o openOptions
	for _, opt := range opts {
		opt(&o)
	}
	gdb, err := gorm.Open(postgres.Open(dsn), &gorm.Config{TranslateError: true, Logger: newLogger(slog.Default())})
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if o.maxOpenConns > 0 {
		sqlDB, err := gdb.DB()
		if err != nil {
			return nil, fmt.Errorf("get database handle: %w", err)
		}
		sqlDB.SetMaxOpenConns(o.maxOpenConns)
	}
	if o.skipMigrate {
		return gdb, nil
	}
	if err := migrate(gdb); err != nil {
		return nil, fmt.Errorf("auto migrate: %w", err)
	}
	return gdb, nil
}

// migrate は advisory lock を取ってから AutoMigrate し、続けて古い索引を消し(dropGitHubAppWorkspaceIndex)、データ移行(runDataMigrations)を流し、
// 最後に mcp モードのロールの付与を揃える(applyMCPGrants)。複数 Pod が同時に起動しても 1 つずつ実行される。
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
		if err := conn.AutoMigrate(&userRow{}, &workspaceRow{}, &workspaceMemberRow{}, &agentRow{}, &serviceAccountRow{}, &invitationRow{}, &teamRow{}, &teamMemberRow{}, &statusRow{}, &labelRow{}, &projectRow{}, &projectParticipantRow{}, &milestoneRow{}, &propertyDefinitionRow{}, &projectPropertySelectionRow{}, &taskRow{}, &taskLabelRow{}, &taskAssigneeRow{}, &taskActivityRow{}, &taskRelationRow{}, &taskAliasRow{}, &commentRow{}, &taskSubscriptionRow{}, &notificationRow{}, &attachmentRow{}, &outboxRow{}, &ruleRow{}, &ruleRunRow{}, &ruleSeedRow{}, &ruleProcessedRow{}, &githubInstallationRow{}, &pullRequestRow{}, &pullRequestReviewRow{}, &commitCheckRow{}, &taskPullRequestRow{}, &taskPullRequestUnlinkRow{}, &githubDeliveryRow{}, &githubCommentRequestRow{}, &automationRequestRow{}, &githubAppRow{}, &githubAppIntentRow{}, &githubReviewAppRow{}, &workRepositoryRow{}, &agentRunRow{}, &agentRunInputRow{}, &agentRunQuestionRow{}, &agentRunStepRow{}, &agentRunToolResultRow{}, &agentSettingsRow{}, &agentTokenUsageRow{}, &agentPushClaimRow{}, &agentRunBranchRow{}, &agentReviewFlowRow{}, &agentRunPullRequestRow{}, &agentRunReviewRow{}, &autofixSettingsRow{}, &oauthClientRow{}, &oauthRequestRow{}, &oauthConnectionRow{}, &oauthCodeRow{}, &oauthTokenRow{}, &dataMigrationRow{}); err != nil {
			return err
		}
		if err := dropGitHubAppWorkspaceIndex(conn); err != nil {
			return err
		}
		if err := runDataMigrations(conn); err != nil {
			return err
		}
		return applyMCPGrants(conn)
	})
}

// legacyGitHubMarkers は 2-B の DB の目印の表。もう作らない表なので、残っていれば 2-B の DB と見なす。
var legacyGitHubMarkers = []string{"github_install_intents", "project_repositories"}

// legacyGitHubTables は 2-B の GitHub 連携の表。App の表(github_apps・github_app_intents)は入れない。
var legacyGitHubTables = []string{
	"github_installations", "github_repositories", "pull_requests", "pull_request_reviews", "commit_checks",
	"task_pull_requests", "task_pull_request_unlinks", "github_deliveries", "project_repositories", "github_install_intents",
}

// legacyGitHubCleanup は 2-B の表の掃除を data_migrations に記録する名前。
const legacyGitHubCleanup = "2026-12-drop-legacy-github-tables"

// dropLegacyGitHubTables は、まだ記録が無ければ、目印の表が残っているときだけ 2-B の GitHub の表を消し(続く
// AutoMigrate が新しい形で作り直す)、掃除を data_migrations に記録する。掃除は 1 回だけで、記録の後に目印と同じ名前の
// 表ができても消さない。2-B の表が無い DB(本番)では何も消さずに記録だけする。AutoMigrate の前に流すので、
// data_migrations の表はここで先に作る。消すのと記録するのは 1 つのトランザクションで行う。
func dropLegacyGitHubTables(conn *gorm.DB) error {
	if err := conn.AutoMigrate(&dataMigrationRow{}); err != nil {
		return err
	}
	return conn.Transaction(func(tx *gorm.DB) error {
		var n int64
		if err := tx.Model(&dataMigrationRow{}).Where("name = ?", legacyGitHubCleanup).Count(&n).Error; err != nil {
			return fmt.Errorf("find data migration %s: %w", legacyGitHubCleanup, err)
		}
		if n > 0 {
			return nil
		}
		if slices.ContainsFunc(legacyGitHubMarkers, func(m string) bool { return tx.Migrator().HasTable(m) }) {
			slog.Warn("drop legacy github tables", "tables", legacyGitHubTables)
			for _, t := range legacyGitHubTables {
				if err := tx.Exec(`DROP TABLE IF EXISTS "` + t + `"`).Error; err != nil {
					return fmt.Errorf("drop legacy table %s: %w", t, err)
				}
			}
		}
		if err := tx.Create(&dataMigrationRow{Name: legacyGitHubCleanup, AppliedAt: time.Now()}).Error; err != nil {
			return fmt.Errorf("record data migration %s: %w", legacyGitHubCleanup, err)
		}
		return nil
	})
}

// newLogger は slog に JSON で出す GORM ロガーを返す。未登録ユーザの検索で毎回出る
// "record not found" は無視し、SQL のバインド値(auth_subject など)は記録しない。
// context.Canceled で終わったクエリは、障害ではないので ERROR にしない(canceledQuietLogger)。
func newLogger(l *slog.Logger) logger.Interface {
	return canceledQuietLogger{logger.NewSlogLogger(l, logger.Config{
		SlowThreshold:             200 * time.Millisecond,
		IgnoreRecordNotFoundError: true,
		ParameterizedQueries:      true,
		LogLevel:                  logger.Warn,
	})}
}

// canceledQuietLogger は、context.Canceled で終わったクエリのエラーを ERROR で記録しない GORM ロガー。そのクエリは
// エラーが無かったものとして扱うので、遅いクエリの WARN などは今までどおり出る。サーバ側の時間切れ(context.DeadlineExceeded)や
// 接続の失敗など、中断でないエラーは今までどおり ERROR で出る。
// 要求の中かどうかは見分けないので、worker・agent の停止などで取り消されたクエリも ERROR にならない。
type canceledQuietLogger struct{ logger.Interface }

func (l canceledQuietLogger) LogMode(level logger.LogLevel) logger.Interface {
	return canceledQuietLogger{l.Interface.LogMode(level)}
}

func (l canceledQuietLogger) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	if errors.Is(err, context.Canceled) {
		err = nil
	}
	l.Interface.Trace(ctx, begin, fc, err)
}

// ParamsFilter は包んだロガーに任せる。GORM はロガーがこのメソッドを持つときだけバインド値を落とすので、無いと
// ParameterizedQueries が効かず、値がログに出る。
func (l canceledQuietLogger) ParamsFilter(ctx context.Context, sql string, params ...any) (string, []any) {
	if f, ok := l.Interface.(gorm.ParamsFilter); ok {
		return f.ParamsFilter(ctx, sql, params...)
	}
	return sql, params
}

// Scan は GORM がロガーを logger.Recorder に差し替えて SQL を組み立て、newLogger の設定を見ない。Recorder の側でも
// バインド値を落とす。
func init() {
	logger.RecorderParamsFilter = func(_ context.Context, sql string, _ ...any) (string, []any) { return sql, nil }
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
		// コミットの前に ctx が終わって巻き戻されていると、Commit は原因を含まない sql.ErrTxDone を返すことがある。
		if ctx.Err() != nil && errors.Is(err, sql.ErrTxDone) {
			return fmt.Errorf("%w: %w", ctx.Err(), err)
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
