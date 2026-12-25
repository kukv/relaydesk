package appgithub

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/kukv/relaydesk/server/internal/app"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

const (
	// ingestBatch は 1 回の Drain で受信の箱から取る配信の数。
	ingestBatch = 20
	// maxDeliveryAttempts は配信を諦めるまでの試行の回数。
	maxDeliveryAttempts = 5
	// 掃除で残す期間(自動化の依頼は、済み・見送りにしてから)。
	deliveryRetention   = 7 * 24 * time.Hour
	checkRetention      = 30 * 24 * time.Hour
	automationRetention = 30 * 24 * time.Hour
)

// authorCheckTimeout はプルリクエストの作者を GitHub で確かめる期限(テストで縮める)。配信は 1 本の列で処理するので、GitHub が
// 遅くても、ほかのワークスペースの取り込みを長く待たせない。過ぎたら一時的な失敗として試し直す。
var authorCheckTimeout = 5 * time.Second

// deliveryBackoff は n 回目の失敗の後、次に試すまでの間隔(n = 1..4)。
var deliveryBackoff = [maxDeliveryAttempts - 1]time.Duration{time.Second, 5 * time.Second, 15 * time.Second, time.Minute}

// errCorruptPayload は配信の本文が読めないこと。試し直しても読めないので、すぐに諦める。
var errCorruptPayload = errors.New("corrupt delivery payload")

// IngestDeps は Ingestor が使うもの。Apps は配信の App の登録から App と API を引く。Tasks はプルリクエストと
// タスクの紐づけ・出来事、Scopes は自動化のスコープ、Locks はワークスペースのロック。Autofix はリポジトリの自動修正の
// 設定(キーの無い PR を保存するかと、自動修正の依頼を積むかの判定に使う)。KeyLinks は、キーを書いた PR をプロジェクトの
// タスクに紐づけてよいリポジトリかの判定。
type IngestDeps struct {
	Repo     Repository
	Apps     AppResolver
	Tx       app.TxRunner
	Events   app.Publisher
	Tasks    TaskLinker
	Scopes   ProjectScoper
	Locks    WorkspaceLocker
	Autofix  AutofixTargets
	KeyLinks KeyLinkPolicy
	Now      func() time.Time
	// WebURL は GitHub の Web の URL。プルリクエストの URL がその下の PR の URL の形かを確かめる。
	WebURL string
}

// Ingestor は受信の箱の配信を 1 本の列として取り込む(worker のロックを持つ 1 台だけが回す)。
type Ingestor struct {
	repo     Repository
	apps     AppResolver
	tx       app.TxRunner
	events   app.Publisher
	tasks    TaskLinker
	scopes   ProjectScoper
	locks    WorkspaceLocker
	autofix  AutofixTargets
	keyLinks KeyLinkPolicy
	now      func() time.Time
	webURL   string
}

func NewIngestor(d IngestDeps) *Ingestor {
	return &Ingestor{
		repo: d.Repo, apps: d.Apps, tx: d.Tx, events: d.Events, tasks: d.Tasks, scopes: d.Scopes, locks: d.Locks, autofix: d.Autofix,
		keyLinks: d.KeyLinks, now: d.Now, webURL: d.WebURL,
	}
}

// Drain は準備のできた配信を受けた順に ingestBatch 件まで取り、1 件ずつ前段の確かめ(verify)をしてから、別の
// トランザクションで処理して処理済みにする。確かめで捨てた配信は処理せずに処理済みにする。失敗した配信は試行の
// 回数を増やして後で試し直し、5 回目の失敗(本文が読めなければ 1 回目)で諦める。失敗した配信の後の配信も待たずに
// 処理する。処理済みにした件数を返す。
func (i *Ingestor) Drain(ctx context.Context) (int, error) {
	ds, err := i.repo.ReadyDeliveries(ctx, i.now(), ingestBatch)
	if err != nil {
		return 0, err
	}
	done := 0
	var round authorRound
	for _, d := range ds {
		// 前段の確かめは GitHub の API を呼ぶことがあるので、トランザクションの外で行う。
		keep, err := i.verify(ctx, d)
		if err == nil {
			err = i.ingest(ctx, d, keep, &round)
		}
		if err == nil {
			done++
			continue
		}
		// 停止の合図で失敗したときは、試行の回数を使わない。
		if ctx.Err() != nil {
			return done, ctx.Err()
		}
		if err := i.fail(ctx, d, err); err != nil {
			return done, err
		}
	}
	return done, nil
}

// ingest は配信 d を 1 つのトランザクションで処理して(keep が偽なら処理せずに)処理済みにする。非公開のプロジェクトのキーに
// 当たって作者を確かめる必要があれば(errAuthorUnchecked)、何も書かずに巻き戻し、トランザクションの外で GitHub から
// 確かめてから処理し直す。
func (i *Ingestor) ingest(ctx context.Context, d Delivery, keep bool, round *authorRound) error {
	run := func(author authorCheck) error {
		return i.tx.InTx(ctx, func(ctx context.Context) error {
			if keep {
				if err := i.process(ctx, d, author); err != nil {
					return err
				}
			}
			return i.repo.MarkDeliveryProcessed(ctx, d.ID, i.now())
		})
	}
	err := run(authorCheck{})
	var unchecked errAuthorUnchecked
	if !errors.As(err, &unchecked) {
		return err
	}
	author, err := i.checkAuthor(ctx, d, unchecked, round)
	if err != nil {
		return err
	}
	return run(author)
}

// isLastAttempt は、今の試行が失敗したら配信を諦めるかを返す。
func (d Delivery) isLastAttempt() bool { return d.Attempts+1 >= maxDeliveryAttempts }

// fail は配信 d の失敗を記録する。配信の本文は記録しない。
func (i *Ingestor) fail(ctx context.Context, d Delivery, cause error) error {
	now := i.now()
	attempts := d.Attempts + 1
	final := d.isLastAttempt() || errors.Is(cause, errCorruptPayload)
	next := now
	if final {
		slog.Error("give up github delivery", "delivery", d.ID, "event", d.Event, "attempt", attempts, "error", cause)
	} else {
		next = now.Add(deliveryBackoff[attempts-1])
		slog.Warn("retry github delivery", "delivery", d.ID, "event", d.Event, "attempt", attempts, "error", cause)
	}
	return i.repo.MarkDeliveryFailed(ctx, d.ID, attempts, next, final, now)
}

// Purge は now から見て、処理済み・失敗から 7 日を過ぎた配信と、30 日より前の CI の行と、済み・見送りから 30 日を過ぎた
// 自動化の依頼と、失効した App の登録の intent を消す。
func (i *Ingestor) Purge(ctx context.Context, now time.Time) error {
	if _, err := i.repo.PurgeDeliveries(ctx, now.Add(-deliveryRetention)); err != nil {
		return err
	}
	if _, err := i.repo.PurgeChecks(ctx, now.Add(-checkRetention)); err != nil {
		return err
	}
	if _, err := i.repo.PurgeAutomation(ctx, now.Add(-automationRetention)); err != nil {
		return err
	}
	if _, err := i.repo.PurgeAppIntents(ctx, now); err != nil {
		return err
	}
	return nil
}

// verify は取り込みの前段で、配信を取り込むか(keep)を決める。トランザクションの外で呼ぶ。
//
//   - 配信の App の登録が無い(消した)なら取り込まない
//   - ポーリングと installation の配信は、ここではインストールを確かめない(ポーリングの配信の App の登録は、process が
//     トランザクションの中で確かめる)
//   - それ以外は本文の installation.id を見る(無ければ取り込まない)。記録済みでなければ、App の JWT で GitHub から
//     読み、App の持ち主のものなら記録して取り込み、違えば取り込まない。読む間に登録が消えていれば記録せずに取り込まない。
//     GitHub に無い(404。この App のインストール
//     でない・消された)ときも取り込まない。それ以外の API の失敗は配信の失敗(後で試し直す)
func (i *Ingestor) verify(ctx context.Context, d Delivery) (bool, error) {
	if d.Event == PollEvent {
		return true, nil
	}
	api, app, err := i.apps.APIForRegistration(ctx, d.Registration)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if d.Event == "installation" {
		return true, nil
	}
	var p struct {
		Installation *struct {
			ID int64 `json:"id"`
		} `json:"installation"`
	}
	if err := decode(d.Payload, &p); err != nil {
		return false, err
	}
	if p.Installation == nil || p.Installation.ID <= 0 {
		return false, nil
	}
	id := github.InstallationID(p.Installation.ID)
	_, err = i.repo.FindInstallation(ctx, d.Registration, id)
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return false, err
	}
	in, err := api.Installation(ctx, int64(id))
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("verify installation %d: %w", id, err)
	}
	if !app.Owns(in) {
		return false, nil
	}
	in.ID, in.Registration, in.WorkspaceID = id, app.Registration, app.WorkspaceID
	// GitHub を読む間に登録が消えていれば、インストールを書かずに取り込まない。
	gone := false
	err = i.tx.InTx(ctx, func(ctx context.Context) error {
		if _, _, err := i.repo.FindAppByRegistration(ctx, app.Registration); errors.Is(err, domain.ErrNotFound) {
			gone = true
			return nil
		} else if err != nil {
			return err
		}
		return i.repo.SaveInstallation(ctx, in)
	})
	if err != nil {
		return false, err
	}
	return !gone, nil
}

// process は配信 1 件をイベントごとに取り込む。トランザクションの中で呼ぶ。配信のワークスペースだけを読み書きし、
// App の登録が消えていれば何もしない。author は作者を確かめた結果(まだ確かめていなければゼロ値)。
func (i *Ingestor) process(ctx context.Context, d Delivery, author authorCheck) error {
	// ポーリングの配信も確かめる(ポーリングの途中で App を消すと、消した後に書いた配信が残るため)。
	app, _, err := i.repo.FindAppByRegistration(ctx, d.Registration)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if d.Event == PollEvent {
		return i.poll(ctx, d.Workspace, d.Payload, author)
	}
	switch d.Event {
	case "installation":
		return i.installation(ctx, app, d.Payload)
	case "pull_request":
		return i.pullRequest(ctx, d.Workspace, d.Payload, author)
	case "pull_request_review":
		return i.review(ctx, d.Workspace, d.Payload, author)
	case "check_suite":
		return i.checkSuite(ctx, d.Workspace, d.Payload)
	case "status":
		return i.status(ctx, d.Workspace, d.Payload)
	}
	return nil
}

type installationPayload struct {
	Action       string `json:"action"`
	Installation struct {
		ID      int64 `json:"id"`
		Account struct {
			ID    int64  `json:"id"`
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"account"`
	} `json:"installation"`
}

// installation は App の持ち主のインストールの created・new_permissions_accepted・unsuspend を記録し、deleted で
// 消す。suspend などの他の action と、持ち主でないインストールは何もしない。読めない・インストールの ID が無い本文は
// errCorruptPayload(本文はエラーに入れない)。
func (i *Ingestor) installation(ctx context.Context, app github.App, raw []byte) error {
	var p installationPayload
	if err := decode(raw, &p); err != nil {
		return err
	}
	if p.Installation.ID <= 0 {
		return fmt.Errorf("%w: missing installation id", errCorruptPayload)
	}
	id := github.InstallationID(p.Installation.ID)
	switch p.Action {
	case "deleted":
		return i.repo.DeleteInstallation(ctx, app.Registration, id)
	case "created", "new_permissions_accepted", "unsuspend":
		a := p.Installation.Account
		in := github.Installation{ID: id, Registration: app.Registration, WorkspaceID: app.WorkspaceID, AccountID: a.ID, Account: a.Login}
		if !app.Owns(in) {
			return nil
		}
		t, err := github.ParseAccountType(a.Type)
		if err != nil {
			return fmt.Errorf("%w: %v", errCorruptPayload, err)
		}
		in.AccountType = t
		return i.repo.SaveInstallation(ctx, in)
	}
	return nil
}
