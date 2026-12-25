// Package appgithub は GitHub 連携のユースケース(App の登録・インストール・配信の取り込み・ポーリング・
// プルリクエストとタスクの紐づけ)。
package appgithub

import (
	"context"
	"errors"
	"fmt"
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

// PullRequestView は画面に返すプルリクエスト。リポジトリの名前は PullRequest.RepositoryName。
type PullRequestView struct {
	PullRequest github.PullRequest
	CI          github.CIState
	Kind        github.LinkKind
}

// Delivery は受信の箱の 1 件(Webhook の配信、またはポーリングの観測)。Registration は受けた App の登録、Workspace は
// その App のワークスペース(取り込みはこのワークスペースだけを読み書きする)。
type Delivery struct {
	ID, Event    string
	Registration github.AppRegistrationID
	Workspace    workspace.ID
	Payload      []byte
	Attempts     int
	ReceivedAt   time.Time
}

// AppIntent は App の登録の開始の記録。管理者が Manifest を始めたときに書き、1 時間で失効する。State は GitHub から
// 戻ったときに照らし合わせる乱数、Registration は作る App の登録 ID(Webhook の URL に入れた値)、Purpose は作る App の用途。
type AppIntent struct {
	ID           uuid.UUID
	User         user.ID
	Workspace    workspace.ID
	Registration github.AppRegistrationID
	Purpose      github.AppPurpose
	State        string
	ExpiresAt    time.Time
}

// PolledInstallation は記録済みのインストールと、その前回のポーリングの時刻(まだなければゼロ値)。
type PolledInstallation struct {
	Installation github.Installation
	PolledAt     time.Time
}

// CommentRequest は PR のコメントの書き直しの依頼 1 件。Attempts は失敗した回数、NextAttemptAt は次に処理する時刻。
// 読んだ Attempts と NextAttemptAt は、処理の後の FinishCommentRequest・RetryCommentRequest が、その間に積み直された
// 依頼を消さない・上書きしないための印にもなる。
type CommentRequest struct {
	PullRequest   github.PullRequestID
	Workspace     workspace.ID
	Attempts      int
	NextAttemptAt time.Time
}

// LinkedTask はプルリクエストに紐づいたタスクと、その今のプロジェクト(tasks から引く)。Kind は紐づけの種類、
// Manual は紐づけたのが GitHub でない(手で紐づけた)とき true。
type LinkedTask struct {
	Task    task.ID
	Project project.ID
	Kind    github.LinkKind
	Manual  bool
}

// Repository は GitHub 連携の永続化(App・インストール・intent・プルリクエスト・レビュー・CI・タスクとの紐づけ・
// 受信の箱)。プルリクエスト・レビュー・CI・紐づけ・外した印は、ワークスペースごとに持つ(同じリポジトリの同じ
// プルリクエストでも、ワークスペースが違えば別の行)。
//
// スコープを受けるメソッドは、そのワークスペース(またはプロジェクト)の行だけを読み書きする。次のメソッドは
// server-architecture.md の「読み取りのスコープ」の例外で、生の ID を受ける。
//
//   - FindInstallation・SaveInstallation・DeleteInstallation・ReplaceInstallations: Webhook の installation の取り込みと
//     取り込みの前段の確かめ(worker。主体が無くスコープを作れない)と、連携の様子の読み取りの前の同期(Service が
//     Scope で読む権限を確かめた後)と、ポーリングの始めの同期(worker。主体が無くスコープを作れない)だけが呼ぶ。
//     App の登録で絞り、記録するのは App の持ち主のインストールだけ。FindInstallation は Service.HasInstallation も呼ぶ
//     (下の項目)。
//   - FindPullRequestForUpdate・SavePullRequest・Reviews・SaveReviews・SaveCheck・ChecksFor・PullRequestsWithHead・
//     LinkedTaskIDs・Link・IsUnlinked・ClearUnlink: 配信の取り込み(worker。主体が無くスコープを作れない。配信の
//     ワークスペースで絞る)と、手動の紐づけ(Service がタスクを ProjectScope で押さえた同じトランザクションの中。
//     LinkByURL と LinkStored)だけが呼ぶ。例外として、worker の自動修正の処理(appautofix.AutofixProcessor。主体が無く
//     スコープを作れない)が、依頼の PR に紐づいたタスクを探すのに LinkedTaskIDs を、依頼の head の commit status を読むのに
//     ChecksFor を、依頼のワークスペースの PR で呼ぶ。読んだ値を利用者に返さない。
//   - PolledInstallations・MarkInstallationPolled・OpenPullRequestRepositories: worker のポーリング(主体が無くスコープを
//     作れない)だけが呼ぶ。App の登録(またはその App のワークスペース)で絞り、読んだ値を利用者に返さない。
//     PolledInstallations は worker のコメントの書き込み(Commenter)と Service.InstallationForRepository(worker の自動修正の
//     処理)も、PR の owner のインストールを探すのに呼ぶ。
//   - FindPullRequest・SavePullRequestComment・ReadyCommentRequests・FinishCommentRequest・RetryCommentRequest・
//     CommentLinks: worker のコメントの書き込み(Commenter。主体が無くスコープを作れない)だけが呼ぶ(FindPullRequest は
//     worker の自動修正の処理も、依頼の PR を読むのに呼ぶ)。読んだ値を利用者に
//     返さない。RequestComment・TouchCommentRequest は、取り込みと手動の紐づけ・外しが、紐づけを変えた同じ
//     トランザクションの中で呼ぶ。
//   - EnqueueAutomation・ReadyAutomation・FindAutomationForUpdate・SaveAutomation: 自動化の依頼の表。EnqueueAutomation は
//     配信の取り込み(worker の Ingestor。主体が無くスコープを作れない)が、配信のワークスペースの PR の CI を保存した同じ
//     トランザクションの中で、依頼の行を足すためだけに呼ぶ(ワークスペースは依頼が持つ)。ReadyAutomation・
//     FindAutomationForUpdate・SaveAutomation は worker の依頼の処理(appautofix.AutofixProcessor。主体が無くスコープを
//     作れない)だけが呼ぶ。読んだ値を
//     利用者に返さない。
//   - InsertDelivery・ReadyDeliveries・MarkDeliveryProcessed・MarkDeliveryFailed・PurgeDeliveries・PurgeChecks:
//     受信の箱。Webhook の受け口(App の secret で署名を確かめた後)と、worker の取り込み・ポーリング・掃除だけが呼ぶ。
//   - PurgeAutomation: worker の掃除(Ingestor.Purge)だけが呼ぶ。ワークスペースをまたいで、済み・見送りにしてから日が経った
//     自動化の依頼を消し、読んだ値を返さない。
//   - CreateAppIntent・FindAppIntent・TakeAppIntent: App の登録の intent は利用者本人の記録。FindAppIntent は GitHub
//     からの戻り(どのワークスペースかはまだ分からない)で本人の ID と state だけで読む。読んだ後に、intent の
//     ワークスペースで Service が権限を確かめる。CreateAppIntent は Scope で権限を確かめた後の、行を足すだけの書き込み。
//   - PurgeAppIntents: worker の掃除(Ingestor.Purge)だけが呼ぶ。利用者をまたいで失効した intent を消し、読んだ値を返さない。
//   - SaveApp・FindApp・DeleteApp: App の登録・削除と連携の様子の読み取り。Service がそのワークスペースの Scope を作って
//     権限を確かめた後(登録は同じトランザクションの中で確かめ直した後)だけ呼ぶ。封じた秘密は利用者に返さない。
//     FindApp は worker のコメントの書き込み(Commenter)と Service.InstallationForRepository(worker の自動修正の処理)も、
//     依頼のワークスペースの App の登録を引くのに呼ぶ。
//     FindApp は ResolveRepository(作業するリポジトリの登録。appproject.WorkRepoService が PermProjectManage を
//     確かめた後に呼ぶ)も、ワークスペースの App の API を作るのに呼ぶ。
//   - FindApp・FindInstallation は Service.HasInstallation と ResolveRepositoryByID(FindApp だけ)も呼ぶ。agent の
//     エージェントの道具が、登録した作業するリポジトリを今の App につなぎ直す(appproject.WorkRepoService.Relink)ため。
//     主体が無くスコープを作れないので、run のワークスペースで呼び、読んだ値を利用者に返さない。
//   - FindReviewerApp・DeleteReviewerApp: レビュー用の App の登録の読み取りと削除。Service がそのワークスペースの Scope を
//     作って権限を確かめた後だけ呼ぶ。封じた秘密は利用者に返さない。例外として、FindReviewerApp は
//     Service.ReviewerForRepository・AppBots・ReviewerBot(agent のエージェントの道具とレビューの流れ。主体が無くスコープを
//     作れない)も、run のワークスペースで Scope なしに呼ぶ(FindApp も同じ。持ち主を実装用の App から引く)。返した API を
//     利用者に返さない。
//     Service.HasReviewerApp(appagentrun.Service が、自動レビューの設定を読み書くとき、メンバーのスコープで権限を確かめた後に、
//     そのワークスペースで呼ぶ)も FindReviewerApp を呼び、登録の有無だけを返す。
//   - LockAppShared: レビュー用の App を保存するトランザクションの最初に、実装用の App があることと持ち主が同じことを
//     確かめ、保存するまで実装用を替えさせないためだけに、Service(CompleteAppManifest と RegisterExistingApp)が
//     そのワークスペース(CompleteAppManifest は intent のワークスペース)の Scope で権限を確かめた後に呼ぶ(同じ
//     トランザクションの中で、保存の前に権限を確かめ直す)。読んだ値は利用者に返さない。
//   - AppIDRegistered: App の登録(既存の App の登録)の前に、Service がそのワークスペースの Scope で権限を確かめた後
//     だけ呼ぶ。ワークスペースをまたいで同じ App の重複を見るため、生の App ID で読む。真偽だけを返し、どのワークスペースかは
//     返さない。
//   - FindAppForUpdate・UpdateApp: 鍵の入れ替えで、Service が Scope で権限を確かめた同じトランザクションの中で呼ぶ。ほかに
//     Service.refreshApp が、GitHub での改名(スラッグ・名前・URL)を登録に写すトランザクションの中で、読んである登録の
//     ワークスペースで呼ぶ(主体の無い agent と、メンバーが開く設定の画面から来るので、権限は確かめない。写すのは GitHub の
//     値だけで、利用者の入力は入らない)。
//   - ReviewApps・SaveReviewApp・DeleteReviewApp: レビューを読む App の一覧と、その追加・削除。Service がそのワークスペースの
//     Scope を作って権限を確かめた後(追加・削除は同じトランザクションの中で確かめた後)に呼ぶ。ReviewApps は
//     Service.ReviewAppsForWorkspace(agent のエージェントの道具。主体が無くスコープを作れない)も、run の
//     ワークスペースで呼ぶ。
//   - FindAppByRegistration・ListApps: Webhook の受け口(URL の登録 ID。ワークスペースはまだ分からない)と、worker の
//     取り込み・ポーリング(主体が無くスコープを作れない)だけが呼ぶ。Webhook の受け口は secret で署名を確かめるだけで、
//     ほかの読んだ値を利用者に返さない。
type Repository interface {
	// FindInstallation は登録 reg のインストール id を返す。無ければ ErrNotFound。
	FindInstallation(ctx context.Context, reg github.AppRegistrationID, id github.InstallationID) (github.Installation, error)
	// SaveInstallation はインストール in を記録する(あれば登録・アカウントなどを上書きする。前回のポーリングの時刻は残す)。
	SaveInstallation(ctx context.Context, in github.Installation) error
	// DeleteInstallation は登録 reg のインストール id を消す。プルリクエストとタスクの紐づけは残す。無ければ何もしない(アンインストールの配信の再送で失敗しないため)。
	DeleteInstallation(ctx context.Context, reg github.AppRegistrationID, id github.InstallationID) error
	// ReplaceInstallations は登録 reg のインストールを ins に差分で入れ替える(無くなったものを消し、残りを記録する)。
	ReplaceInstallations(ctx context.Context, reg github.AppRegistrationID, ins []github.Installation) error
	// AppInstallations はスコープのワークスペースの、今の実装用の App のインストールをアカウント名の順に返す。
	AppInstallations(ctx context.Context, ws access.WorkspaceScope) ([]github.Installation, error)
	// ReviewerInstallations はスコープのワークスペースの、今のレビュー用の App のインストールをアカウント名の順に返す。
	ReviewerInstallations(ctx context.Context, ws access.WorkspaceScope) ([]github.Installation, error)
	// FindInstallationByAccount はスコープのワークスペースの、今の実装用の App の登録のインストールを、アカウント名 login
	// (大文字小文字を区別しない)で読む。無ければ ErrNotFound。
	FindInstallationByAccount(ctx context.Context, ws access.WorkspaceScope, login string) (github.Installation, error)

	// PolledInstallations は登録 reg のインストールを ID の順に、前回のポーリングの時刻つきで返す。
	PolledInstallations(ctx context.Context, reg github.AppRegistrationID) ([]PolledInstallation, error)
	// MarkInstallationPolled は登録 reg のインストール id の前回のポーリングの時刻を at にする。無ければ何もしない。
	MarkInstallationPolled(ctx context.Context, reg github.AppRegistrationID, id github.InstallationID, at time.Time) error
	// OpenPullRequestRepositories はワークスペース ws に保存済みでオープンのプルリクエストがあるリポジトリを、ID の順に
	// 1 つずつ返す(ID と、保存した名前の 1 つだけ)。
	OpenPullRequestRepositories(ctx context.Context, ws workspace.ID) ([]github.Repository, error)
	// StoredPullRequestNumbers はワークスペース ws に保存済みの、リポジトリ repo のプルリクエストの番号を昇順に返す。
	StoredPullRequestNumbers(ctx context.Context, ws workspace.ID, repo github.RepositoryID) ([]int, error)

	// FindPullRequestForUpdate はワークスペース ws の、リポジトリ repo の番号 number のプルリクエストの行を FOR UPDATE で
	// 読む。無ければ ErrNotFound。トランザクションの中で呼ぶ。
	FindPullRequestForUpdate(ctx context.Context, ws workspace.ID, repo github.RepositoryID, number int) (github.PullRequest, error)
	// SavePullRequest はプルリクエストを保存する(無ければ作る)。同じワークスペース・リポジトリ・番号の別の行があれば
	// ErrConflict。
	SavePullRequest(ctx context.Context, p github.PullRequest) error
	// FindPullRequest はプルリクエスト pr の行を読む(ロックしない)。無ければ ErrNotFound。
	FindPullRequest(ctx context.Context, pr github.PullRequestID) (github.PullRequest, error)
	// SavePullRequestComment はプルリクエスト pr の comment_id だけを書く(SavePullRequest は書かない)。
	SavePullRequestComment(ctx context.Context, pr github.PullRequestID, commentID int64) error
	// RequestComment はプルリクエスト pr のコメントの書き直しの依頼を積む。すでにあれば attempts を 0・次の時刻を at に戻す。
	RequestComment(ctx context.Context, ws workspace.ID, pr github.PullRequestID, at time.Time) error
	// ReadyCommentRequests は次の時刻が now 以前の依頼を、次の時刻・プルリクエスト ID の古い順に limit 件まで返す。
	ReadyCommentRequests(ctx context.Context, now time.Time, limit int) ([]CommentRequest, error)
	// TouchCommentRequest は、プルリクエスト pr の依頼があれば attempts を 0・次の時刻を at に戻す。無ければ何もしない
	// (積まない)。
	TouchCommentRequest(ctx context.Context, pr github.PullRequestID, at time.Time) error
	// FinishCommentRequest は依頼 req を消す。req を読んだ後に積み直された(失敗の回数か次の時刻が変わった)依頼と、
	// 無い依頼には何もしない。
	FinishCommentRequest(ctx context.Context, req CommentRequest) error
	// RetryCommentRequest は依頼 req の失敗の回数を attempts、次の時刻を next にする。req を読んだ後に積み直された依頼と、
	// 無い依頼には何もしない。
	RetryCommentRequest(ctx context.Context, req CommentRequest, attempts int, next time.Time) error
	// EnqueueAutomation は自動化の依頼 r を積む。同じプルリクエスト・head の SHA・種類の依頼がすでにあれば何もしない
	// (エラーにもしない)。
	EnqueueAutomation(ctx context.Context, r github.AutomationRequest) error
	// ReadyAutomation は待ちの依頼のうち、次の時刻が now 以前のものを、次の時刻の古い順に limit 件まで返す。
	ReadyAutomation(ctx context.Context, now time.Time, limit int) ([]github.AutomationRequest, error)
	// FindAutomationForUpdate は依頼 id を FOR UPDATE で読む。無ければ ErrNotFound。トランザクションの中で呼ぶ。
	FindAutomationForUpdate(ctx context.Context, id github.AutomationRequestID) (github.AutomationRequest, error)
	// SaveAutomation は依頼 r の状態・理由・次の時刻・終えた時刻を書く。無ければ ErrNotFound。
	SaveAutomation(ctx context.Context, r github.AutomationRequest) error
	// PurgeAutomation は済み・見送りにした時刻(FinishedAt)が before より前の依頼を消し、消した数を返す。待ちの依頼は消さない。
	PurgeAutomation(ctx context.Context, before time.Time) (int64, error)
	// CommentLinks はプルリクエスト pr に紐づいたタスクのキー(プロジェクトの今のキーと番号)と種類を、キーの文字列の順に返す。
	CommentLinks(ctx context.Context, pr github.PullRequestID) ([]github.CommentLink, error)
	// Reviews はプルリクエスト id の人ごとの最新のレビューを返す。
	Reviews(ctx context.Context, id github.PullRequestID) (map[int64]github.ReviewObservation, error)
	// SaveReviews はプルリクエスト id の人ごとの最新のレビューを latest に差分で入れ替える。
	SaveReviews(ctx context.Context, id github.PullRequestID, latest map[int64]github.ReviewObservation) error
	// SaveCheck はワークスペース ws の CI の観測を保存する。同じ鍵の行より c の UpdatedAt が古ければ上書きしない(同じ時刻なら上書きする。
	// GitHub の時刻は秒の単位なので、同じ秒の実行中 → 成功を取りこぼさないため)。
	SaveCheck(ctx context.Context, ws workspace.ID, c github.CheckObservation) error
	// ChecksFor はワークスペース ws の、リポジトリ repo のコミット sha の CI の行を鍵の順に返す。
	ChecksFor(ctx context.Context, ws workspace.ID, repo github.RepositoryID, sha string) ([]github.CheckObservation, error)
	// PullRequestsWithHead はワークスペース ws の、リポジトリ repo の head が sha のプルリクエストを返す。
	PullRequestsWithHead(ctx context.Context, ws workspace.ID, repo github.RepositoryID, sha string) ([]github.PullRequest, error)

	// LinkedTaskIDs はプルリクエスト id に紐づいたタスクを ID 昇順に返す。プロジェクトはタスクの今のもの。
	LinkedTaskIDs(ctx context.Context, id github.PullRequestID) ([]LinkedTask, error)
	// Link はタスク t とプルリクエスト pr を種類 kind で紐づける。足したら true、すでにあれば false(種類は変えない)。
	Link(ctx context.Context, ws workspace.ID, t task.ID, pr github.PullRequestID, by activity.ActorKind, kind github.LinkKind) (bool, error)
	// SetLinkKind はワークスペース ws のタスク t とプルリクエスト pr の紐づけの種類を kind にする。紐づけが無ければ何もしない。
	SetLinkKind(ctx context.Context, ws workspace.ID, t task.ID, pr github.PullRequestID, kind github.LinkKind) error
	// Unlink はスコープのプロジェクトのタスク t とプルリクエスト pr の紐づけを消し、手で外した印を書く。消したら true、
	// 紐づいていなければ(タスクがスコープのプロジェクトに無いときも)何もせず false。
	Unlink(ctx context.Context, ps access.ProjectScope, t task.ID, pr github.PullRequestID) (bool, error)
	// IsUnlinked はタスク t とプルリクエスト pr に手で外した印があるかを返す。
	IsUnlinked(ctx context.Context, t task.ID, pr github.PullRequestID) (bool, error)
	// ClearUnlink はタスク t とプルリクエスト pr の手で外した印を消す。無ければ何もしない。
	ClearUnlink(ctx context.Context, t task.ID, pr github.PullRequestID) error
	PullRequestStore
	// CountForTask はスコープのプロジェクトのタスク t に紐づいたプルリクエストのうち、閉じる紐づけ(closes)だけを
	// 状態ごとに数える(出来事の写しとルールの「すべてマージ済み」に使う。参照は数えない)。
	CountForTask(ctx context.Context, ps access.ProjectScope, t task.ID) (github.PullRequestCounts, error)
	// CountsForTasks はスコープのプロジェクトのタスク ids それぞれの数を、参照も含めて返す(画面の表示に使う)。
	// 紐づいたプルリクエストが無いタスクは入れない。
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

	// CreateAppIntent は App の登録の intent を足す。
	CreateAppIntent(ctx context.Context, i AppIntent) error
	// FindAppIntent は利用者 user の、now に失効していない、state が一致する intent を返す。無ければ ErrNotFound。
	FindAppIntent(ctx context.Context, user user.ID, state string, now time.Time) (AppIntent, error)
	// TakeAppIntent は intent id を消す(1 回だけ使える)。無ければ ErrNotFound。
	TakeAppIntent(ctx context.Context, id uuid.UUID) error
	// PurgeAppIntents は now に失効している(ExpiresAt が now 以前の)App の登録の intent を消し、消した数を返す。
	PurgeAppIntents(ctx context.Context, now time.Time) (int64, error)
	// SaveApp は App を、利用者 by が登録したものとして封じた秘密 sealed とともに保存する。同じワークスペースに
	// 同じ用途の App がすでにあるか、同じ App ID の App がどこかのワークスペース・用途にあれば ErrConflict。
	SaveApp(ctx context.Context, app github.App, by user.ID, sealed []byte) error
	// AppIDRegistered はどこかのワークスペース・用途に、App ID appID の App の登録があるかを返す。
	AppIDRegistered(ctx context.Context, appID int64) (bool, error)
	// FindAppForUpdate はワークスペース ws の用途 purpose の App の行を FOR UPDATE で押さえ、App と封じた秘密を返す。
	// 無ければ ErrNotFound。
	FindAppForUpdate(ctx context.Context, ws workspace.ID, purpose github.AppPurpose) (github.App, []byte, error)
	// UpdateApp は登録 ID が app.Registration の行のスラッグ・名前・URL・client ID・持ち主のログイン名と封じた秘密 sealed
	// だけを書き換える(持ち主の ID と種類・App ID・用途・ワークスペース・登録した人は変えない)。無ければ ErrNotFound。
	UpdateApp(ctx context.Context, app github.App, sealed []byte) error
	// FindApp はワークスペース ws の実装用の App と封じた秘密を返す。無ければ ErrNotFound。
	FindApp(ctx context.Context, ws workspace.ID) (github.App, []byte, error)
	// LockAppShared はワークスペース ws の実装用の App の行を FOR SHARE で押さえて読む(DeleteApp と直列にするため)。無ければ
	// ErrNotFound。トランザクションの中で呼ぶ。
	LockAppShared(ctx context.Context, ws workspace.ID) (github.App, error)
	// FindReviewerApp はワークスペース ws のレビュー用の App と封じた秘密を返す。無ければ ErrNotFound。
	FindReviewerApp(ctx context.Context, ws workspace.ID) (github.App, []byte, error)
	// FindAppByRegistration は登録 id の App(用途を問わない)と封じた秘密を返す。無ければ ErrNotFound。
	FindAppByRegistration(ctx context.Context, id github.AppRegistrationID) (github.App, []byte, error)
	// ListApps はすべてのワークスペースの実装用の App を登録 ID の順に返す。
	ListApps(ctx context.Context) ([]github.App, error)
	// DeleteApp はワークスペース ws の実装用の App と、その登録のインストール・未処理の配信と、そのワークスペースの App の
	// 登録の intent(レビュー用のものも)・コメントの書き直しの依頼を消す。レビュー用の App の登録とインストール、プルリクエストと
	// 紐づけ、レビューを読む App の一覧は残す。実装用の App が無ければ ErrNotFound。
	DeleteApp(ctx context.Context, ws workspace.ID) error
	// DeleteReviewerApp はワークスペース ws のレビュー用の App とその登録のインストールだけを消す。無ければ ErrNotFound。
	DeleteReviewerApp(ctx context.Context, ws workspace.ID) error

	// ReviewApps はワークスペース ws でエージェントがレビューを読んでよい App を、スラッグの順に返す。
	ReviewApps(ctx context.Context, ws workspace.ID) ([]github.ReviewApp, error)
	// SaveReviewApp は App app を、利用者 by が足したものとしてワークスペース ws の一覧に足す。同じ UserID のものが
	// すでにあれば ErrConflict。
	SaveReviewApp(ctx context.Context, ws workspace.ID, app github.ReviewApp, by user.ID) error
	// DeleteReviewApp はワークスペース ws の一覧から UserID が userID の App を消す。無ければ ErrNotFound。
	DeleteReviewApp(ctx context.Context, ws workspace.ID, userID int64) error
}

// API は 1 つの App の GitHub の REST API(infra/githubapi の Client が満たす)。インストールの ID は GitHub の数値で受ける。
type API interface {
	// App はこの API の App を App の JWT で読む(スラッグ・名前・URL は GitHub の改名で変わる)。返す App の Owner・
	// Registration・WorkspaceID・Purpose は空。App が GitHub に無ければ domain.ErrNotFound、読んだ App の ID が違う・値が欠けているなら
	// domain.ErrValidation。ほかの失敗は下の push のものと同じく分類する。
	App(ctx context.Context) (github.App, error)
	// AppInstallations は App のインストールを App の JWT で全ページ読む。エージェントの道具(登録したリポジトリのつなぎ直し)も
	// 呼ぶので、InstallationRepositories とともに、失敗は下の push のものと同じく分類する(呼び出しの上限は
	// github.ErrRateLimited でもある)。
	AppInstallations(ctx context.Context) ([]github.Installation, error)
	// Installation はインストールを App の JWT で読む。
	Installation(ctx context.Context, id int64) (github.Installation, error)
	// InstallationRepositories はインストールで見えるリポジトリを返す。
	InstallationRepositories(ctx context.Context, installation int64) ([]github.Repository, error)
	// PullRequestByName はリポジトリの名前(owner/repo)でプルリクエストを 1 件読む。リポジトリの ID と名前は GitHub の
	// 値(base.repo)を入れる。
	PullRequestByName(ctx context.Context, installation int64, fullName string, number int) (github.PullRequestObservation, error)
	// RecentPullRequests は更新の新しい順にプルリクエストの 1 ページ目を読む。
	RecentPullRequests(ctx context.Context, installation int64, repo github.Repository) ([]github.PullRequestObservation, error)
	// Reviews はプルリクエストのレビューを読む。
	Reviews(ctx context.Context, installation int64, repo github.Repository, number int) ([]github.ReviewObservation, error)
	// Checks はコミット sha の CI(check suite と commit status)を読む。エージェントの read_pull_request も呼ぶので、失敗は
	// 下の push のものと同じく分類する(呼び出しの上限は github.ErrRateLimited でもある)。
	Checks(ctx context.Context, installation int64, repo github.Repository, sha string) ([]github.CheckObservation, error)
	// OpenIssues はリポジトリ(owner/repo)の開いている Issue を新しい順に全ページ読む(PR は除く)。App に Issues の
	// 読み取り権限が無いときは domain.ErrValidation(`github issues permission not granted`)。
	OpenIssues(ctx context.Context, installation int64, fullName string) ([]github.IssueObservation, error)
	// Issue は Issue を 1 件読む。PR のときも返す(PullRequest が true)。無い・消された(410)ときは domain.ErrNotFound、
	// 権限が無いときは OpenIssues と同じ。移された Issue は転送先(番号が違う)を返しうる。
	Issue(ctx context.Context, installation int64, fullName string, number int) (github.IssueObservation, error)
	// FindLinkComment は PR(issue)のコメントのうち、この App が書いた relaydesk のコメント(本文が
	// github.LinkCommentHeading で始まる)の ID を返す。該当するコメントが無いとき、または PR が無いときは
	// domain.ErrNotFound。
	FindLinkComment(ctx context.Context, installation int64, fullName string, number int) (int64, error)
	// CreateIssueComment は PR(issue)にコメントを作り、その ID を返す。
	CreateIssueComment(ctx context.Context, installation int64, fullName string, number int, body string) (int64, error)
	// UpdateIssueComment はコメントの本文を書き換える。コメントが無ければ domain.ErrNotFound、GitHub が受け付けなければ
	// github.ErrRejected。
	UpdateIssueComment(ctx context.Context, installation int64, fullName string, commentID int64, body string) error

	// 以下はエージェントがブランチを push して PR を作るためのもの。失敗は、5xx・429・呼び出しの上限・接続の失敗を
	// ErrTransient で、403 を PermissionError で、404 を domain.ErrNotFound で、422 を GitHub の文つきの
	// domain.ErrValidation で包む。書き込み(blob・tree・commit・ref・PR)は、そのリポジトリ 1 つに絞った書き込みの
	// トークンで呼ぶ。

	// ScopedToken はリポジトリを scope に絞ったインストールのトークンを取る。呼ぶたびに取り直す(使い回さない)。
	ScopedToken(ctx context.Context, installation int64, scope github.TokenScope) (token string, expiresAt time.Time, err error)
	// Repo はリポジトリを名前(owner/repo)で読む。
	Repo(ctx context.Context, installation int64, fullName string) (github.RepoInfo, error)
	// Branch はブランチを読む。無ければ domain.ErrNotFound。
	Branch(ctx context.Context, installation int64, fullName, branch string) (github.BranchInfo, error)
	// BranchRules はブランチ branch に効く ruleset の規則の type を全ページ読む。規則が無ければ空。
	BranchRules(ctx context.Context, installation int64, fullName, branch string) ([]string, error)
	// CreateBlob は content の blob を作り、その SHA を返す。
	CreateBlob(ctx context.Context, installation int64, fullName string, content []byte) (sha string, err error)
	// CreateTree は baseTree に entries を重ねたツリーを作り、その SHA を返す。BlobSHA が空の項目はそのパスを消す。
	CreateTree(ctx context.Context, installation int64, fullName, baseTree string, entries []github.TreeEntry) (sha string, err error)
	// IsAncestor はコミット ancestor が descendant の祖先(同じコミットを含む)かを返す。どちらかのコミットが無ければ
	// domain.ErrNotFound。
	IsAncestor(ctx context.Context, installation int64, fullName, ancestor, descendant string) (bool, error)
	// CommitTree はコミット sha のツリーの SHA を返す。
	CommitTree(ctx context.Context, installation int64, fullName, sha string) (treeSHA string, err error)
	// CreateCommit はコミットを作り、その SHA を返す。
	CreateCommit(ctx context.Context, installation int64, fullName string, c github.NewCommit) (sha string, err error)
	// CreateRef はブランチ branch を sha で作る。
	CreateRef(ctx context.Context, installation int64, fullName, branch, sha string) error
	// UpdateRef はブランチ branch を sha へ早送りで進める(force にしない)。早送りでなければ domain.ErrConflict。
	UpdateRef(ctx context.Context, installation int64, fullName, branch, sha string) error
	// OpenPullRequestForHead は同じリポジトリのブランチ branch を head にした開いている PR を返す。無ければ
	// domain.ErrNotFound。
	OpenPullRequestForHead(ctx context.Context, installation int64, fullName, branch string) (number int, url string, err error)
	// CreatePullRequest は head を base へ入れる PR を作る。
	CreatePullRequest(ctx context.Context, installation int64, fullName, head, base, title, body string) (number int, url string, err error)

	// 以下はエージェントが PR・CI・レビューを読む道具と CI 待ちのためのもの。失敗は push のものと同じく、5xx・429・
	// 呼び出しの上限・接続の失敗を ErrTransient で、403 を PermissionError で、404 を domain.ErrNotFound で包む。

	// PullRequestHead はプルリクエストの今の head(ブランチ・SHA・リポジトリ)と状態を読む。
	PullRequestHead(ctx context.Context, installation int64, fullName string, number int) (github.PullRequestHead, error)
	// CheckRuns はコミット sha の check run を全ページ読む。
	CheckRuns(ctx context.Context, installation int64, fullName, sha string) ([]github.CheckRun, error)
	// Job は GitHub Actions のジョブ jobID を読む。無ければ domain.ErrNotFound。
	Job(ctx context.Context, installation int64, fullName string, jobID int64) (github.Job, error)
	// Writers はリポジトリに書き込める人(write・maintain・admin)の user.id を全ページ読む。
	Writers(ctx context.Context, installation int64, fullName string) ([]int64, error)
	// Collaborator はログイン名 login の利用者の、リポジトリでの権限を読む。GitHub が 404 を返したら(協力者でない・その
	// 名前の利用者がいない)、権限なし(none)の値を返す。インストールのトークンを取れないときの 404 は domain.ErrNotFound。
	Collaborator(ctx context.Context, installation int64, fullName, login string) (github.Collaborator, error)
	// ReviewDetails はプルリクエストのレビューのうち from が通す投稿者の新しい limit 件を、本文を先頭の bodyRunes 文字に
	// 切って古い順に返す。withheld は from が通さなかった件数。
	ReviewDetails(ctx context.Context, installation int64, fullName string, number, limit, bodyRunes int, from github.Reviewers) (reviews []github.ReviewDetail, withheld int, err error)
	// ReviewComments はプルリクエストの行ごとのレビューコメントのうち from が通す投稿者の新しい limit 件を、本文を先頭の
	// bodyRunes 文字に切って新しい順に返す。withheld は、limit 件そろって読むのをやめるまでに from が通さなかった件数。
	ReviewComments(ctx context.Context, installation int64, fullName string, number, limit, bodyRunes int, from github.Reviewers) (comments []github.ReviewComment, withheld int, err error)
	// ReviewBot は App のスラッグ slug の Bot を読む。無ければ domain.ErrNotFound、Bot でなければ domain.ErrValidation。
	// レビューを読む App の追加(Service.AddReviewApp)と、ワークスペースの App の Bot の照合(Service.AppBots・
	// ReviewerBot)が呼ぶ。スラッグは改名で変わり、空いたものは他人が取りうるので、照合は App を読んだ直後の値で呼ぶ。
	ReviewBot(ctx context.Context, installation int64, slug string) (github.ReviewApp, error)
	// 以下はレビュー用の App がプルリクエストにコメントのレビューを書くためのもの(レビュー用の App の API で呼ぶ)。
	// 失敗は push のものと同じく分類する。レビューを書くトークンは pull_requests の書き込みと metadata の読み取りだけを、
	// そのリポジトリ 1 つに絞って取る(Write とは別)。

	// ReviewableLines はプルリクエストの差分で右側(変更後)にコメントできる行を、ファイルのパスごとに全ページ読む。
	// patch の無いファイルは空の集まりになる。
	ReviewableLines(ctx context.Context, installation int64, fullName string, number int) (map[string]map[int]bool, error)
	// CreateReview はコミット sha のプルリクエストにコメントのレビュー(event は COMMENT だけ)を作り、その ID を返す。
	// 差分の外の行が 1 件でもあると GitHub は全体を断る(422 は domain.ErrValidation)ので、cs は ReviewableLines で絞ってから渡す。
	CreateReview(ctx context.Context, installation int64, fullName string, number int, sha, body string, cs []github.NewReviewComment) (int64, error)
	// FindReview はプルリクエストのレビューのうち、投稿者の user.id が author で本文に marker を含むものの ID を返す。
	// 無ければ domain.ErrNotFound。
	FindReview(ctx context.Context, installation int64, fullName string, number int, author int64, marker string) (int64, error)

	// JobLog は GitHub Actions のジョブ jobID のログの末尾 maxBytes バイトを読む。切ったら先頭に
	// "…(先頭の N バイトを省略)\n" を付ける。ログの転送先から読めなければ ErrJobLogUnavailable で包み、文に転送先の
	// ホスト名を入れる。API が直に返したログを読み切れないときも ErrJobLogUnavailable。保存期限を過ぎたログ(410)と、
	// たどらない転送(API と別のホストへのもの・2 回目のもの)などのほかに分類の無い答えは github.ErrRejected。
	JobLog(ctx context.Context, installation int64, fullName string, jobID int64, maxBytes int) (string, error)
}

// ErrJobLogUnavailable は GitHub Actions のジョブのログの転送先に繋がらない・転送先が 2xx を返さない・ログを読み切れない
// こと。agent の外向きの通信の設定で塞がれうるので、一時的な失敗として呼び直さない。
var ErrJobLogUnavailable = errors.New("github actions job log unavailable")

// ErrReviewerNotInstalled は、レビュー用の App がリポジトリに入っていないこと(App の登録はあるが、持ち主のインストールの
// どれでもそのリポジトリが見えない)。App の登録が無いことは domain.ErrNotFound で、これとは別。
var ErrReviewerNotInstalled = errors.New("reviewer app is not installed on the repository")

// ErrTransient は GitHub の API の失敗が一時的なこと(5xx・429・呼び出しの上限・接続の失敗)。間を空ければ通りうる。
var ErrTransient = errors.New("github api transient failure")

// PermissionError は GitHub が App の権限の不足で要求を断ったこと(403)。Needed は応答の
// X-Accepted-GitHub-Permissions の値(要る権限。GitHub が返さなければ空)。
type PermissionError struct {
	Needed string
}

func (e PermissionError) Error() string {
	return "github app lacks permission: " + e.Needed
}

// AppBotError はワークスペースの App の Bot を GitHub で引けなかったこと。実装用とレビュー用のどちらかと、引くのに使った
// スラッグ(App を読めなかったときは登録のもの)を持つ。失敗の種類は Err に残す。
type AppBotError struct {
	Purpose github.AppPurpose
	Slug    string
	Err     error
}

func (e AppBotError) Error() string {
	return fmt.Sprintf("find bot of the workspace's %s github app %q: %v", e.Purpose, e.Slug, e.Err)
}

func (e AppBotError) Unwrap() error { return e.Err }

// AppResolver は App の登録から、その App と API を引く(Service が満たす)。登録が無ければ ErrNotFound。
type AppResolver interface {
	APIForRegistration(ctx context.Context, id github.AppRegistrationID) (API, github.App, error)
	// SyncInstallations は登録 id の App のインストールを GitHub から読み直し、持ち主のものだけに入れ替える。GitHub の
	// API はトランザクションの外で呼ぶ。
	SyncInstallations(ctx context.Context, id github.AppRegistrationID) error
}

// AutofixTargets はワークスペースで GitHub のリポジトリの Renovate の自動修正がオンの設定を引く(appproject.AutofixService が
// 満たす)。
type AutofixTargets interface {
	// AutofixSettingsFor はワークスペース ws で GitHub のリポジトリ githubRepo をオンにしている設定を返す。無ければ
	// ErrNotFound。DB だけを読む(取り込みのトランザクションの中で呼んでよい)。
	AutofixSettingsFor(ctx context.Context, ws workspace.ID, githubRepo int64) (project.AutofixSettings, error)
}

// KeyLinkPolicy は、タスクのキーを書いたプルリクエストをプロジェクトに自動で紐づけてよいリポジトリかを判定する
// (appproject.WorkRepoService が満たす)。
type KeyLinkPolicy interface {
	// LinksByKeyFrom は、ワークスペース ws のプロジェクト p のタスクに、GitHub のリポジトリ repo のプルリクエストを作者を
	// 問わずに紐づけてよいかを返す。偽なら、リポジトリに書き込める作者のものだけを紐づける。DB だけを読む。呼び出し元の
	// トランザクションの中で呼ぶ。
	LinksByKeyFrom(ctx context.Context, ws workspace.ID, p project.ID, repo github.RepositoryID) (bool, error)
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
