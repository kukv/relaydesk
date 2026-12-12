// Package appgithub は GitHub 連携のユースケース(インストール・リポジトリの紐づけ・配信の取り込み・ポーリング・
// プルリクエストとタスクの紐づけ)。
package appgithub

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/activity"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// Intent はインストールの開始の記録。管理者がインストールまたはアカウントの接続を始めたときに書き、10 分で失効する。
// Verified は OAuth の戻りで、その利用者が GitHub でアクセスできると確かめたインストール(結べる候補)。
type Intent struct {
	ID        uuid.UUID
	User      user.ID
	Workspace workspace.ID
	ExpiresAt time.Time
	Verified  []github.Installation
}

// InstallationView はワークスペースに結ばれたインストールと、そのリポジトリの数。
type InstallationView struct {
	Installation    github.Installation
	RepositoryCount int
}

// ProjectRepository はプロジェクトに紐づけたリポジトリ。Default は既定のリポジトリの印。
type ProjectRepository struct {
	Repository github.Repository
	Default    bool
}

// PolledRepository はポーリングするリポジトリと、前回ポーリングした時刻(まだならゼロ値)。
type PolledRepository struct {
	Repository github.Repository
	PolledAt   time.Time
}

// PullRequestView は画面に返すプルリクエスト。Repository はリポジトリを外した後なら ID だけを持つ。
type PullRequestView struct {
	PullRequest github.PullRequest
	Repository  github.Repository
	CI          github.CIState
}

// Delivery は受信の箱の 1 件(Webhook の配信、またはポーリングの観測)。
type Delivery struct {
	ID, Event  string
	Payload    []byte
	Attempts   int
	ReceivedAt time.Time
}

// AppIntent は App の登録の開始の記録。管理者が Manifest を始めたときに書き、1 時間で失効する。State は GitHub から
// 戻ったときに照らし合わせる乱数、Registration は作る App の登録 ID(Webhook の URL に入れた値)。
type AppIntent struct {
	ID           uuid.UUID
	User         user.ID
	Workspace    workspace.ID
	Registration github.AppRegistrationID
	State        string
	ExpiresAt    time.Time
}

// LinkedTask はプルリクエストに紐づいたタスクと、その今のプロジェクト(tasks から引く)。
type LinkedTask struct {
	Task    task.ID
	Project project.ID
}

// Repository は GitHub 連携の永続化(インストール・intent・リポジトリ・プロジェクトとリポジトリの紐づけ・
// プルリクエスト・レビュー・CI・タスクとの紐づけ・受信の箱)。
//
// スコープを受けるメソッドは、そのワークスペース(またはプロジェクト)の行だけを読み書きする。次のメソッドは
// server-architecture.md の「読み取りのスコープ」の例外で、生の ID を受ける。
//
//   - CreateIntent・LatestIntent・SetVerified・TakeIntent: intent は利用者本人の記録。LatestIntent は OAuth の
//     戻り(どのワークスペースかはまだ分からない)で本人の ID だけで読む。TakeIntent の後に、intent のワークスペースで
//     Service が権限を確かめる。CreateIntent は Scope で権限を確かめた後の、行を足すだけの書き込み。
//   - InstallationWorkspaces: OAuth の戻りで、その利用者が GitHub でアクセスできると確かめたインストールが、どこかの
//     ワークスペースに結ばれているかを求める。Service は intent のワークスペースと同じかどうかの真偽だけを返し、
//     別のワークスペースの ID は利用者に返さない。
//   - BindInstallation・DeleteInstallation・AddRepositories・RemoveRepositories: インストールの完了(intent の
//     ワークスペースで権限を確かめた同じトランザクションの中)と、Webhook の installation・installation_repositories
//     の取り込み(worker)だけが呼ぶ。リポジトリのワークスペースは、いつもインストールの行のものを入れる。
//   - BoundRepository・PolledRepositories・MarkPolled・FindPullRequestForUpdate・SavePullRequest・Reviews・
//     SaveReviews・SaveCheck・ChecksFor・PullRequestsWithHead・LinkedTaskIDs・Link・IsUnlinked・ClearUnlink:
//     配信の取り込み・ポーリング(worker。主体が無くスコープを作れない)と、手動の紐づけ(Service がタスクを
//     ProjectScope で押さえた同じトランザクションの中)だけが呼ぶ。読んだ値を利用者に返さない。
//   - InsertDelivery・ReadyDeliveries・MarkDeliveryProcessed・MarkDeliveryFailed・PurgeDeliveries・PurgeChecks:
//     受信の箱。Webhook の受け口(署名を確かめた後。ワークスペースはまだ分からない)と、worker の取り込み・掃除だけが呼ぶ。
//   - PurgeIntents: worker の掃除(Ingestor.Purge)だけが呼ぶ。利用者をまたいで失効した intent を消し、読んだ値を返さない。
//   - CreateAppIntent・FindAppIntent・TakeAppIntent: App の登録の intent は利用者本人の記録。FindAppIntent は GitHub
//     からの戻り(どのワークスペースかはまだ分からない)で本人の ID と state だけで読む。読んだ後に、intent の
//     ワークスペースで Service が権限を確かめる。CreateAppIntent は Scope で権限を確かめた後の、行を足すだけの書き込み。
//   - PurgeAppIntents: worker の掃除(Ingestor.Purge)だけが呼ぶ。利用者をまたいで失効した intent を消し、読んだ値を返さない。
//   - SaveApp・FindApp・DeleteApp: App の登録・削除と連携の様子の読み取り。Service がそのワークスペースの Scope を作って
//     権限を確かめた後(登録は同じトランザクションの中で確かめ直した後)だけ呼ぶ。封じた秘密は利用者に返さない。
//   - FindAppByRegistration・ListApps: Webhook の受け口(URL の登録 ID。ワークスペースはまだ分からない)と、worker の
//     取り込み・ポーリング(主体が無くスコープを作れない)だけが呼ぶ。読んだ値を利用者に返さない。
type Repository interface {
	// CreateIntent は intent を足す。
	CreateIntent(ctx context.Context, i Intent) error
	// LatestIntent は利用者 user の、now に失効していない最新の intent を返す。無ければ ErrNotFound。
	LatestIntent(ctx context.Context, user user.ID, now time.Time) (Intent, error)
	// SetVerified は intent id の確かめたインストールを置き換える。無ければ ErrNotFound。
	SetVerified(ctx context.Context, id uuid.UUID, ins []github.Installation) error
	// TakeIntent は intent id を消す(1 回だけ使える)。無ければ ErrNotFound。
	TakeIntent(ctx context.Context, id uuid.UUID) error
	// BindInstallation はインストール in をそのワークスペースに結び、リポジトリを repos に差分で入れ替える(無くなった
	// リポジトリはプロジェクトの紐づけも消す)。別のワークスペースに結ばれていれば ErrConflict。
	BindInstallation(ctx context.Context, in github.Installation, repos []github.Repository) error
	// InstallationWorkspaces はインストール ids のうち、どこかのワークスペースに結ばれているものの、結ばれた
	// ワークスペースを返す。結ばれていないインストールは入れない。
	InstallationWorkspaces(ctx context.Context, ids []github.InstallationID) (map[github.InstallationID]workspace.ID, error)
	// Installations はスコープのワークスペースのインストールを、リポジトリの数つきでアカウント名の順に返す。
	Installations(ctx context.Context, ws access.WorkspaceScope) ([]InstallationView, error)
	// DeleteInstallation はインストールと、そのリポジトリ・プロジェクトの紐づけを消す。プルリクエストとタスクの紐づけは
	// 残す。無ければ何もしない(アンインストールの配信の再送で失敗しないため)。
	DeleteInstallation(ctx context.Context, id github.InstallationID) error
	// AddRepositories はインストール id にリポジトリを足す(あれば名前などを上書きする)。インストールが無ければ ErrNotFound。
	AddRepositories(ctx context.Context, id github.InstallationID, repos []github.Repository) error
	// RemoveRepositories はインストール id のリポジトリ ids と、そのプロジェクトの紐づけを消す。プルリクエストと
	// タスクの紐づけは残す。無いリポジトリは無視する。
	RemoveRepositories(ctx context.Context, id github.InstallationID, ids []github.RepositoryID) error

	// WorkspaceRepositories はスコープのワークスペースのリポジトリを名前の順に返す。
	WorkspaceRepositories(ctx context.Context, ws access.WorkspaceScope) ([]github.Repository, error)
	// FindRepositoryByName はスコープのワークスペースのリポジトリを owner/repo の名前(大文字小文字を区別しない)で
	// 読む。無ければ ErrNotFound。
	FindRepositoryByName(ctx context.Context, ws access.WorkspaceScope, fullName string) (github.Repository, error)
	// ProjectRepositories はスコープのプロジェクトに紐づけたリポジトリを名前の順に返す。
	ProjectRepositories(ctx context.Context, ps access.ProjectScope) ([]ProjectRepository, error)
	// SetProjectRepositories はスコープのプロジェクトに紐づけるリポジトリを rs に差分で入れ替える。スコープの
	// ワークスペースに無いリポジトリが含まれていれば ErrValidation(unknown repository)で、何も変えない。
	SetProjectRepositories(ctx context.Context, ps access.ProjectScope, rs []ProjectRepository) error
	// BoundRepository はリポジトリ id と、それを紐づけたプロジェクト(ID 昇順。無ければ空)を返す。リポジトリが
	// 無ければ ErrNotFound。
	BoundRepository(ctx context.Context, id github.RepositoryID) (github.Repository, []project.ID, error)
	// PolledRepositories はプロジェクトに紐づいたリポジトリを、前回ポーリングした時刻つきで返す。
	PolledRepositories(ctx context.Context) ([]PolledRepository, error)
	// MarkPolled はリポジトリ id をポーリングした時刻を at にする。
	MarkPolled(ctx context.Context, id github.RepositoryID, at time.Time) error

	// FindPullRequestForUpdate はリポジトリ repo の番号 number のプルリクエストの行を FOR UPDATE で読む。無ければ
	// ErrNotFound。トランザクションの中で呼ぶ。
	FindPullRequestForUpdate(ctx context.Context, repo github.RepositoryID, number int) (github.PullRequest, error)
	// SavePullRequest はプルリクエストを保存する(無ければ作る)。同じリポジトリ・番号の別の行があれば ErrConflict。
	SavePullRequest(ctx context.Context, p github.PullRequest) error
	// Reviews はプルリクエスト id の人ごとの最新のレビューを返す。
	Reviews(ctx context.Context, id github.PullRequestID) (map[int64]github.ReviewObservation, error)
	// SaveReviews はプルリクエスト id の人ごとの最新のレビューを latest に差分で入れ替える。
	SaveReviews(ctx context.Context, id github.PullRequestID, latest map[int64]github.ReviewObservation) error
	// SaveCheck は CI の観測を保存する。同じ鍵の行より c の UpdatedAt が古ければ上書きしない(同じ時刻なら上書きする。
	// GitHub の時刻は秒の単位なので、同じ秒の実行中 → 成功を取りこぼさないため)。
	SaveCheck(ctx context.Context, c github.CheckObservation) error
	// ChecksFor はリポジトリ repo のコミット sha の CI の行を鍵の順に返す。
	ChecksFor(ctx context.Context, repo github.RepositoryID, sha string) ([]github.CheckObservation, error)
	// PullRequestsWithHead はリポジトリ repo の、head が sha のプルリクエストを返す。
	PullRequestsWithHead(ctx context.Context, repo github.RepositoryID, sha string) ([]github.PullRequest, error)

	// LinkedTaskIDs はプルリクエスト id に紐づいたタスクを ID 昇順に返す。プロジェクトはタスクの今のもの。
	LinkedTaskIDs(ctx context.Context, id github.PullRequestID) ([]LinkedTask, error)
	// Link はタスク t とプルリクエスト pr を紐づける。足したら true、すでにあれば false。
	Link(ctx context.Context, ws workspace.ID, t task.ID, pr github.PullRequestID, by activity.ActorKind) (bool, error)
	// Unlink はスコープのプロジェクトのタスク t とプルリクエスト pr の紐づけを消し、手で外した印を書く。消したら true、
	// 紐づいていなければ(タスクがスコープのプロジェクトに無いときも)何もせず false。
	Unlink(ctx context.Context, ps access.ProjectScope, t task.ID, pr github.PullRequestID) (bool, error)
	// IsUnlinked はタスク t とプルリクエスト pr に手で外した印があるかを返す。
	IsUnlinked(ctx context.Context, t task.ID, pr github.PullRequestID) (bool, error)
	// ClearUnlink はタスク t とプルリクエスト pr の手で外した印を消す。無ければ何もしない。
	ClearUnlink(ctx context.Context, t task.ID, pr github.PullRequestID) error
	// TaskPullRequests はスコープのプロジェクトのタスク t に紐づいたプルリクエストを、CI の結果つきで返す。
	TaskPullRequests(ctx context.Context, ps access.ProjectScope, t task.ID) ([]PullRequestView, error)
	// CountForTask はスコープのプロジェクトのタスク t に紐づいたプルリクエストを状態ごとに数える。
	CountForTask(ctx context.Context, ps access.ProjectScope, t task.ID) (github.PullRequestCounts, error)
	// CountsForTasks はスコープのプロジェクトのタスク ids それぞれの数を返す。紐づいたプルリクエストが無いタスクは
	// 入れない。
	CountsForTasks(ctx context.Context, ps access.ProjectScope, ids []task.ID) (map[task.ID]github.PullRequestCounts, error)

	// InsertDelivery は配信を未処理の行として足す(最初の試行は ReceivedAt)。同じ配信 ID がすでにあれば false。
	InsertDelivery(ctx context.Context, d Delivery) (bool, error)
	// ReadyDeliveries は未処理・未失敗で、次の試行の時刻が now 以前の配信を、受けた順(seq)に limit 件まで返す。
	ReadyDeliveries(ctx context.Context, now time.Time, limit int) ([]Delivery, error)
	// MarkDeliveryProcessed は配信 id を at に処理済みにする。
	MarkDeliveryProcessed(ctx context.Context, id string, at time.Time) error
	// MarkDeliveryFailed は配信 id の試行の回数を attempts に、次の試行を next にする。final なら諦めた印として
	// failed_at に at を入れる(以後 ReadyDeliveries に出ない)。
	MarkDeliveryFailed(ctx context.Context, id string, attempts int, next time.Time, final bool, at time.Time) error
	// PurgeDeliveries は before より前に処理済み・失敗にした配信を消し、消した数を返す。未処理の配信は消さない。
	PurgeDeliveries(ctx context.Context, before time.Time) (int64, error)
	// PurgeChecks は UpdatedAt が before より前の CI の行を消し、消した数を返す。
	PurgeChecks(ctx context.Context, before time.Time) (int64, error)
	// PurgeIntents は now に失効している(ExpiresAt が now 以前の)intent を消し、消した数を返す。
	PurgeIntents(ctx context.Context, now time.Time) (int64, error)

	// CreateAppIntent は App の登録の intent を足す。
	CreateAppIntent(ctx context.Context, i AppIntent) error
	// FindAppIntent は利用者 user の、now に失効していない、state が一致する intent を返す。無ければ ErrNotFound。
	FindAppIntent(ctx context.Context, user user.ID, state string, now time.Time) (AppIntent, error)
	// TakeAppIntent は intent id を消す(1 回だけ使える)。無ければ ErrNotFound。
	TakeAppIntent(ctx context.Context, id uuid.UUID) error
	// PurgeAppIntents は now に失効している(ExpiresAt が now 以前の)App の登録の intent を消し、消した数を返す。
	PurgeAppIntents(ctx context.Context, now time.Time) (int64, error)
	// SaveApp は App を、利用者 by が登録したものとして封じた秘密 sealed とともに保存する。同じワークスペースに
	// すでにあれば ErrConflict。
	SaveApp(ctx context.Context, app github.App, by user.ID, sealed []byte) error
	// FindApp はワークスペース ws の App と封じた秘密を返す。無ければ ErrNotFound。
	FindApp(ctx context.Context, ws workspace.ID) (github.App, []byte, error)
	// FindAppByRegistration は登録 id の App と封じた秘密を返す。無ければ ErrNotFound。
	FindAppByRegistration(ctx context.Context, id github.AppRegistrationID) (github.App, []byte, error)
	// ListApps はすべての App を登録 ID の順に返す。
	ListApps(ctx context.Context) ([]github.App, error)
	// DeleteApp はワークスペース ws の App と、そのワークスペースの App の登録の intent を消す。プルリクエストと
	// 紐づけは残す。無ければ ErrNotFound。
	DeleteApp(ctx context.Context, ws workspace.ID) error
}

// API は GitHub の REST API(infra/githubapi の Client が満たす)。インストールの ID は GitHub の数値で受ける。
type API interface {
	// ExchangeCode は OAuth の code を user access token に換える。
	ExchangeCode(ctx context.Context, code string) (string, error)
	// UserInstallations は user access token の利用者がアクセスできるインストールを返す。
	UserInstallations(ctx context.Context, userToken string) ([]github.Installation, error)
	// Installation はインストールを App の JWT で読む。
	Installation(ctx context.Context, id int64) (github.Installation, error)
	// InstallationRepositories はインストールで見えるリポジトリを返す。
	InstallationRepositories(ctx context.Context, installation int64) ([]github.Repository, error)
	// PullRequest はプルリクエストを 1 件読む。
	PullRequest(ctx context.Context, installation int64, repo github.Repository, number int) (github.PullRequestObservation, error)
	// RecentPullRequests は更新の新しい順にプルリクエストの 1 ページ目を読む。
	RecentPullRequests(ctx context.Context, installation int64, repo github.Repository) ([]github.PullRequestObservation, error)
	// Reviews はプルリクエストのレビューを読む。
	Reviews(ctx context.Context, installation int64, repo github.Repository, number int) ([]github.ReviewObservation, error)
	// Checks はコミット sha の CI(check suite と commit status)を読む。
	Checks(ctx context.Context, installation int64, repo github.Repository, sha string) ([]github.CheckObservation, error)
}

// Scoper はワークスペースのスコープを作る(appworkspace.Service が満たす)。メンバーでなければ ErrNotFound。
type Scoper interface {
	Scope(ctx context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error)
}

// ProjectScoper はプロジェクトのスコープを作る(appproject.Service が満たす)。メンバーでない・プロジェクトが無い・
// 見られないのいずれも ErrNotFound。
type ProjectScoper interface {
	ProjectScope(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, error)
	// LockedProjectScope はワークスペースの行を FOR SHARE で押さえてから ProjectScope を作る。
	LockedProjectScope(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, error)
	// AutomationScope はワークスペースの行を FOR SHARE で押さえてから、自動化のスコープを作る。プロジェクトが無ければ
	// ErrNotFound。
	AutomationScope(ctx context.Context, ws workspace.ID, id project.ID) (access.ProjectScope, error)
}
