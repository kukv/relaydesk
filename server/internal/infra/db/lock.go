package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"log/slog"
	"time"

	"gorm.io/gorm"
)

// OutboxLeaderKey は送信箱の中継と掃除を 1 台に絞る advisory lock のキー("outbox")。migrateLockKey とは別の値。
const OutboxLeaderKey int64 = 0x6f7574626f78

// GitHubIngestLeaderKey は GitHub の配信の取り込みと掃除を 1 台に絞る advisory lock のキー("ghingest")。
// migrateLockKey・OutboxLeaderKey とは別の値。
const GitHubIngestLeaderKey int64 = 0x6768696e67657374

// GitHubPollLeaderKey は GitHub のポーリングを 1 台に絞る advisory lock のキー("ghpoll")。他のキーとは別の値。
const GitHubPollLeaderKey int64 = 0x6768706f6c6c

// AgentRunLeaderKey はエージェントの run を進めるループを 1 台に絞る advisory lock のキー("agentrun")。他のキーとは別の値。
const AgentRunLeaderKey int64 = 0x6167656e7472756e

const (
	// leaderRetryEvery はロックを取れなかった(または失った)台が取り直す間隔。
	leaderRetryEvery = 5 * time.Second
	// leaderUnlockTimeout は手放すときに待つ上限。
	leaderUnlockTimeout = 5 * time.Second
)

// Leader は Postgres のセッション単位の advisory lock で、同じキーの台のうち 1 台だけに work を回させる。
// ロックは専用の接続(プールを通さない sql.Conn)で持つ。接続が切れればロックも消えるので、
// 接続が壊れたらロックを失ったものとして取り直す。
type Leader struct {
	db  *gorm.DB
	key int64
}

func NewLeader(gdb *gorm.DB, key int64) *Leader {
	return &Leader{db: gdb, key: key}
}

// Run は ctx が終わるまで、ロックを取れた間だけ every ごとに work を呼ぶ。取れなければ 5 秒ごとに取り直す。
func (l *Leader) Run(ctx context.Context, every time.Duration, work func(ctx context.Context)) {
	sqlDB, err := l.db.DB()
	if err != nil {
		slog.Error("leader: get sql db", "error", err)
		return
	}
	for ctx.Err() == nil {
		l.tryLead(ctx, sqlDB, every, work)
		select {
		case <-ctx.Done():
		case <-time.After(leaderRetryEvery):
		}
	}
}

// tryLead はロックを取り、取れたら接続が壊れるか ctx が終わるまで work を回す。work に渡す ctx は、ロックを持っている
// 間だけ生きる(tryLead から戻るときに取り消す)。work が始めた goroutine も、リーダーでなくなれば止まる。
func (l *Leader) tryLead(ctx context.Context, sqlDB *sql.DB, every time.Duration, work func(ctx context.Context)) {
	c, err := sqlDB.Conn(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("leader: acquire connection", "error", err)
		}
		return
	}
	var got bool
	if err := c.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", l.key).Scan(&got); err != nil || !got {
		if err != nil && ctx.Err() == nil {
			slog.Error("leader: try lock", "error", err)
		}
		discardIfBroken(c, err)
		_ = c.Close()
		return
	}
	defer l.release(c)
	// release より先に取り消す(ロックを手放す前に work の ctx を終わらせる)。
	lctx, cancel := context.WithCancel(ctx)
	defer cancel()

	t := time.NewTicker(every)
	defer t.Stop()
	for {
		// 接続が切れたら、ロックも消えているので手放す。
		if err := c.PingContext(lctx); err != nil {
			if lctx.Err() == nil {
				slog.Warn("leader: lost connection", "error", err)
			}
			return
		}
		work(lctx)
		select {
		case <-lctx.Done():
			return
		case <-t.C:
		}
	}
}

// release はロックを手放して接続をプールへ返す。手放せなければ、ロックを持ったまま
// プールに残さないよう、接続ごと捨てる。
func (l *Leader) release(c *sql.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), leaderUnlockTimeout)
	defer cancel()
	// 接続がすでに閉じていれば、ロックも接続と一緒に消えている。
	if _, err := c.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", l.key); err != nil && !errors.Is(err, sql.ErrConnDone) {
		slog.Warn("leader: unlock", "error", err)
		discardIfBroken(c, err)
	}
	_ = c.Close()
}

// discardIfBroken は err があるとき、接続をプールへ戻さず閉じさせる(ロックを持ったままの再利用を防ぐ)。
func discardIfBroken(c *sql.Conn, err error) {
	if err == nil {
		return
	}
	_ = c.Raw(func(any) error { return driver.ErrBadConn })
}
