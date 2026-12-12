package appgithub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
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
	// 掃除で残す期間。
	deliveryRetention = 7 * 24 * time.Hour
	checkRetention    = 30 * 24 * time.Hour
)

// deliveryBackoff は n 回目の失敗の後、次に試すまでの間隔(n = 1..4)。
var deliveryBackoff = [maxDeliveryAttempts - 1]time.Duration{time.Second, 5 * time.Second, 15 * time.Second, time.Minute}

// errCorruptPayload は配信の本文が読めないこと。試し直しても読めないので、すぐに諦める。
var errCorruptPayload = errors.New("corrupt delivery payload")

// IngestDeps は Ingestor が使うもの。WebURL は GitHub の Web の URL(配信のリポジトリには html_url が無いので、
// リポジトリの URL を {WebURL}/{owner}/{repo} で作る)。Tasks はプルリクエストとタスクの紐づけ・出来事、Scopes は
// 自動化のスコープ、Locks はワークスペースのロック。
type IngestDeps struct {
	Repo   Repository
	Tx     app.TxRunner
	Events app.Publisher
	Tasks  TaskLinker
	Scopes ProjectScoper
	Locks  WorkspaceLocker
	WebURL string
	Now    func() time.Time
}

// Ingestor は受信の箱の配信を 1 本の列として取り込む(worker のロックを持つ 1 台だけが回す)。
type Ingestor struct {
	repo   Repository
	tx     app.TxRunner
	events app.Publisher
	tasks  TaskLinker
	scopes ProjectScoper
	locks  WorkspaceLocker
	webURL string
	now    func() time.Time
}

func NewIngestor(d IngestDeps) *Ingestor {
	return &Ingestor{
		repo: d.Repo, tx: d.Tx, events: d.Events, tasks: d.Tasks, scopes: d.Scopes, locks: d.Locks,
		webURL: strings.TrimRight(d.WebURL, "/"), now: d.Now,
	}
}

// Drain は準備のできた配信を受けた順に ingestBatch 件まで取り、1 件ずつ別のトランザクションで処理して処理済みに
// する。失敗した配信は試行の回数を増やして後で試し直し、5 回目の失敗(本文が読めなければ 1 回目)で諦める。
// 失敗した配信の後の配信も待たずに処理する。処理済みにした件数を返す。
func (i *Ingestor) Drain(ctx context.Context) (int, error) {
	ds, err := i.repo.ReadyDeliveries(ctx, i.now(), ingestBatch)
	if err != nil {
		return 0, err
	}
	done := 0
	for _, d := range ds {
		err := i.tx.InTx(ctx, func(ctx context.Context) error {
			if err := i.process(ctx, d); err != nil {
				return err
			}
			return i.repo.MarkDeliveryProcessed(ctx, d.ID, i.now())
		})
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

// fail は配信 d の失敗を記録する。配信の本文は記録しない。
func (i *Ingestor) fail(ctx context.Context, d Delivery, cause error) error {
	now := i.now()
	attempts := d.Attempts + 1
	final := attempts >= maxDeliveryAttempts || errors.Is(cause, errCorruptPayload)
	next := now
	if final {
		slog.Error("give up github delivery", "delivery", d.ID, "event", d.Event, "attempt", attempts, "error", cause)
	} else {
		next = now.Add(deliveryBackoff[attempts-1])
		slog.Warn("retry github delivery", "delivery", d.ID, "event", d.Event, "attempt", attempts, "error", cause)
	}
	return i.repo.MarkDeliveryFailed(ctx, d.ID, attempts, next, final, now)
}

// Purge は now から見て、処理済み・失敗から 7 日を過ぎた配信と、30 日より前の CI の行と、失効した intent(App の
// 登録の intent も)を消す。
func (i *Ingestor) Purge(ctx context.Context, now time.Time) error {
	if _, err := i.repo.PurgeDeliveries(ctx, now.Add(-deliveryRetention)); err != nil {
		return err
	}
	if _, err := i.repo.PurgeChecks(ctx, now.Add(-checkRetention)); err != nil {
		return err
	}
	if _, err := i.repo.PurgeIntents(ctx, now); err != nil {
		return err
	}
	if _, err := i.repo.PurgeAppIntents(ctx, now); err != nil {
		return err
	}
	return nil
}

// process は配信 1 件をイベントごとに取り込む。トランザクションの中で呼ぶ。
func (i *Ingestor) process(ctx context.Context, d Delivery) error {
	switch d.Event {
	case "installation":
		return i.installation(ctx, d.Payload)
	case "installation_repositories":
		return i.installationRepositories(ctx, d.Payload)
	case "pull_request":
		return i.pullRequest(ctx, d.Payload)
	case "pull_request_review":
		return i.review(ctx, d.Payload)
	case "check_suite":
		return i.checkSuite(ctx, d.Payload)
	case "status":
		return i.status(ctx, d.Payload)
	case PollEvent:
		return i.poll(ctx, d.Payload)
	}
	return nil
}

type repositoryPayload struct {
	ID       int64  `json:"id"`
	FullName string `json:"full_name"`
	Private  bool   `json:"private"`
}

type installationPayload struct {
	Action       string `json:"action"`
	Installation struct {
		ID int64 `json:"id"`
	} `json:"installation"`
	RepositoriesAdded   []repositoryPayload `json:"repositories_added"`
	RepositoriesRemoved []repositoryPayload `json:"repositories_removed"`
}

// decodeInstallation は installation・installation_repositories の本文を読む。読めない・インストールの ID が
// 無いときは errCorruptPayload(本文はエラーに入れない)。
func decodeInstallation(raw []byte) (installationPayload, error) {
	var p installationPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, fmt.Errorf("%w: %v", errCorruptPayload, err)
	}
	if p.Installation.ID <= 0 {
		return p, fmt.Errorf("%w: missing installation id", errCorruptPayload)
	}
	return p, nil
}

// installation は deleted でインストールを消す。created は結ばない(結ぶのはインストールの完了だけ)。suspend・
// unsuspend などの他の action は何もしない。
func (i *Ingestor) installation(ctx context.Context, raw []byte) error {
	p, err := decodeInstallation(raw)
	if err != nil {
		return err
	}
	if p.Action != "deleted" {
		return nil
	}
	return i.repo.DeleteInstallation(ctx, github.InstallationID(p.Installation.ID))
}

// installationRepositories は added でリポジトリを足し、removed でリポジトリとそのプロジェクトの紐づけを消す。
// 結ばれていないインストールなら何もしない。
func (i *Ingestor) installationRepositories(ctx context.Context, raw []byte) error {
	p, err := decodeInstallation(raw)
	if err != nil {
		return err
	}
	id := github.InstallationID(p.Installation.ID)
	switch p.Action {
	case "added":
		repos := make([]github.Repository, 0, len(p.RepositoriesAdded))
		for _, r := range p.RepositoriesAdded {
			if r.ID <= 0 || r.FullName == "" {
				return fmt.Errorf("%w: repository without id or name", errCorruptPayload)
			}
			repos = append(repos, github.Repository{
				ID: github.RepositoryID(r.ID), FullName: r.FullName, Private: r.Private, URL: i.webURL + "/" + r.FullName,
			})
		}
		if err := i.repo.AddRepositories(ctx, id, repos); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		return nil
	case "removed":
		ids := make([]github.RepositoryID, 0, len(p.RepositoriesRemoved))
		for _, r := range p.RepositoriesRemoved {
			if r.ID <= 0 {
				return fmt.Errorf("%w: repository without id", errCorruptPayload)
			}
			ids = append(ids, github.RepositoryID(r.ID))
		}
		return i.repo.RemoveRepositories(ctx, id, ids)
	}
	return nil
}
