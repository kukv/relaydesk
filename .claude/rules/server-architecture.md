---
paths:
  - "server/**/*.go"
---

# Server Architecture

`server/` の層と依存方向、サービス・トランザクション・Repository の置き場所、DI の規約。

## Rule

### 層と依存方向

```
http(Gin handler・エラー変換・SPA 配信)
  │
  ▼
app(ユースケース = Service、Repository / 外部境界の interface、TxRunner)
  ▲
  │
infra(db = GORM、auth = JWKS・userinfo、eventbus = NATS、storage = S3 互換のオブジェクトストレージ)

domain(集約・値オブジェクト・ドメインエラー)← どの層からも参照してよい
config(環境変数の読込)← main と infra が参照する
```

- 依存は `http → app ← infra`。`domain` は `domain` 自身と標準ライブラリ・`github.com/google/uuid` 以外を import しない。server 内のパッケージでは、`app` は `domain` と `app` だけを import する。
- `app` は `infra` / `http` を import しない。`domain` は他のどの層も import しない。

### Service(`app/<ctx>/service.go`)

- 薄い orchestration に留める。`Scope` を作る → スコープでロックして集約を読む(`FindForUpdate(scope)`)→ 集約のメソッドを `scope` 付きで呼ぶ(権限は集約が判定する)→ `Save` する。
- 判定・計算・状態遷移は集約に置く(`server-domain.md`)。Service に `if` でビジネス判定を書かない。
- 公開メソッドの引数・戻り値は値オブジェクトと集約で表し、生の `string` / `int` を引き回さない(詳細は `server-domain.md`)。区分の判定は区分の型の述語メソッドで書き、Service / handler / infra で区分の定数と `==` 比較しない。
- 第 1 引数は `ctx context.Context`、操作するユーザーは `actor` で受ける。

### 読み取りのスコープ

ワークスペースに属するデータを読む Repository のメソッドは、ワークスペース ID ではなく `access.WorkspaceScope` を受け取る。`WorkspaceScope` を作ってよいのは `app/workspace` の `Service.Scope` だけ(メンバーでなければ `ErrNotFound`)。

プロジェクトの中のデータを読み書きする Repository のメソッドは `access.ProjectScope` を受け取り、そのプロジェクトの行だけを対象にする。`ProjectScope` を作ってよいのは `app/project` の `Service.ProjectScope` だけ(`LockedProjectScope` はワークスペースの行を押さえてからこれを呼ぶ)。ワークスペースのメンバーでない・プロジェクトが無い・見られない(非公開で参加者でない)のいずれも、区別せず `ErrNotFound`。

エージェントのスコープ: エージェントを主体とする `WorkspaceScope` を作ってよいのは `appworkspace.Service.AgentScope`(エージェントがそのワークスペースのメンバーでなければ `ErrNotFound`)だけ、`ProjectScope` を作ってよいのは `appproject.Service` の `AgentProjectScope`・`LockedAgentProjectScope` だけ。役割は人と同じ `Project.RoleFor` で求め、チームは引かない(エージェントはチームに入らない)。見られなければ `ErrNotFound`。これらを呼ぶのは `apptask.Service` の `ReadAsAgent`・`UpdateAsAgent`・`StartAsAgent`・`PullRequestsAsAgent`・`CreateSubtasksAsAgent`・`OpenBlockersAsAgent`・`HandBackAsAgent` と `appcomment.Service` の `ListAsAgent`・`PostAsAgent`・`PostQuestionAsAgent`・`PostProgressAsAgent`、それと `appagentrun.Tools`(`AgentScope` でワークスペースのステータスを読むためだけ)だけで、その呼び出し元は agent の `appagentrun.Executor` だけ。例外は HTTP の `appagentrun.Service.ApproveProposal` で、`CreateSubtasksAsAgent`(ほかからは呼ばない。エージェントの道具からも呼ばない)と、終わりのコメントを書く `PostAsAgent` を、承認する人の権限(タスクの編集)を確かめたトランザクションの中で呼ぶ。`PostProgressAsAgent`(通知を誰にも送らない `PostAsAgent`)は、続きのあるレビューの流れの途中のコメントと、修正の run が子タスクへの分割の承認で終わった(承認のコメントが依頼者をメンションしている)流れの終わりのコメントを書く `Executor` だけが呼ぶ。`Executor` は、自動の流れを始める前にレビュー役がタスクを見られるかを、レビュー役を主体にした `ReadAsAgent` で確かめる(読んだ値は使わない)。自動化の実装の run が push した既存の PR(自動化の run が直した Renovate の PR)がまだ開いていてタスクに紐づいているかと作者を、実装の run を主体にした `PullRequestsAsAgent` で読む(流れの候補を決めるのにだけ使う。人の依頼の run が push した PR は流れにも、人の頼んだレビューの候補にも入れない。自動修正を使わないプロジェクトは、自動修正の入口の前と同じに振る舞う)。自動化の run を終えるときは、終わりの文を決める前に(トランザクションの外で)、同じ読み取りで流れに回るかを確かめる(回らなければ連絡先に成功を知らせる)。流れの見回り(`Executor.WatchFlows`)は、次に動かすエージェントを主体にした `ReadAsAgent` で見られるかとタスクの今のプロジェクトを確かめ、レビュー役を主体にした `PullRequestsAsAgent` で流れの PR がタスクに紐づいたかを見て、流れを終えるコメントを、流れのエージェントを主体にした `PostAsAgent`(か `PostProgressAsAgent`)で書き、自動化の run が始めた流れが解決しないまま終わるときは、同じエージェントを主体にした `HandBackAsAgent` でタスクを連絡先に戻す(どれも run の行は無く、行為者は流れの依頼者の代わりのエージェント)。エージェントの読み書きは自動化のスコープ(`AutomationScope`)を使わず、いつもエージェント自身のスコープで可視性と権限を確かめる。行為者は `agentrun.Run.Actor()`(エージェントが依頼者の代わりに。`CreateSubtasksAsAgent` は `ActorFor` で、承認した人の代わりに)で、履歴・通知・送信箱・SSE の合図は人の変更と同じ経路(apptask の `update`・`saveCreated`、appcomment の `post`)を通す(`PostProgressAsAgent` は通知だけを省く)。

プロジェクトをまたいで読むメソッド(プロジェクトの一覧など)は `access.WorkspaceScope` を受け取り、`infra/db/visibility.go` の `visibleProjectIDs` で「見られるプロジェクト」に絞る。可視性の SQL はこの 1 か所だけに書き、domain の `Project.RoleFor` と同じ条件に保つ(`http` の `TestProjectAPI_VisibilityConsistent` が両者のずれを検査する)。

生のワークスペース ID(や招待 ID)を受け取ってよいのは、次の Repository メソッドだけ。

- `FindMembership`: スコープを作るための読み取り。メンバーでなければ `ErrNotFound`(ワークスペースの有無を区別しない)。
- `FindByIDForUpdate` と `FindInvitationForInviteeForUpdate`: 招待された本人の承認・辞退。本人はまだメンバーではなく `Scope` を作れないので、招待のメールアドレスと本人の確認済みメールアドレスの一致(`Invitation.Accept` / `Decline`)で守る。
- `LockWorkspaceShared`: チーム・プロジェクト・ステータス・ラベル・プロパティ定義・タスクを変える操作の最初に、ワークスペースを `FOR SHARE` で押さえる。非メンバーと同じ `ErrNotFound` を返す。
- `AddMember`: メンバーの行を 1 つ足すだけの書き込み(すでにメンバーなら何もしない)。`Service.EnsureServiceAccount` だけが、ワークスペースを `LockWorkspaceShared` で押さえた同じトランザクションの中で呼ぶ。`EnsureServiceAccount` もスコープを受けないので、呼び出し元が権限を確かめた同じトランザクションの中で呼ぶ(今の呼び出し元は、`PermProjectManage` を確かめた後の `appproject.AutofixService.Update` だけ)。
- `appworkspace.Service.ServiceAccount`: 生のワークスペース ID でサービスアカウントの ID を引くだけの読み取り(作らない。無ければ `ErrNotFound`)。`appproject.AutofixService` の `Update`(`PermProjectManage` を確かめた後に、オフにするとき外すサービスアカウントを引く)と `TargetFor`(主体を持たない worker。引いたサービスアカウントのスコープでプロジェクトを読み、設定の画面と同じ判定で参照先の警告を出す)・`AutofixSettingsFor`(`TargetFor` の設定だけ。警告は読まない)と、`AutofixEnabled`・`AutofixContact`(主体を持たない agent の `appagentrun.Executor` が、自動化の run を 1 手ごとに止めるかと、終えるときに人に戻すかと人に戻す連絡先を決めるのと(`AutofixEnabled` は run を終えるときにも読む。`automatedEndFor`・`notifyFor` が、終わりの文を決める前に設定がオンのままかを読み直し、オフなら人に戻さず成功も知らせない)、自動化の run が始めたレビューの流れが終わるときに知らせる・人に戻す連絡先を決める(流れを始めた run のプロジェクトで引く)のと、CI を通して完了した自動化の run が自動のレビューに回らないときに成功を知らせる連絡先を決めるのに呼ぶ。サービスアカウントのスコープで run のプロジェクトを読み、連絡先は設定の画面の警告と同じ判定で確かめる。読んだ値を利用者に返さない)だけが呼ぶ。
- `appproject.AutofixRepository.EnabledForRepository`: ワークスペースで GitHub のリポジトリをオンにしている自動修正の設定を、生のワークスペース ID と GitHub のリポジトリ ID で読む(アーカイブ済みのプロジェクトの設定は除く)。`AutofixService.TargetFor`(主体を持たない worker)と、`AutofixService.Update`(`PermProjectManage` を確かめた後に、ほかのプロジェクトがオンにしているかを見る。読んだ値は衝突の判定にだけ使い、利用者に返さない)だけが呼ぶ。同時にオンにしたときは、`project_autofix_settings` の部分一意索引(ワークスペースと GitHub のリポジトリ、`enabled` の行だけ)で後の方の保存が `ErrConflict` になる。
- `appproject.AutofixRepository.DisableForAgent`: エージェントを消すトランザクションの中で動かすフック(`appproject.AutofixAgentRemovalHook`)だけが呼ぶ。そのエージェントを選んだオンの設定をオフにし、そのプロジェクトの人の参加者からワークスペースのサービスアカウントを外す。
- サービスアカウントの参加は自動修正の設定(`AutofixService.Update` が集約の `SyncAutofixAccount` で)と、エージェントの削除と作業リポジトリの登録の削除のフック(`DisableForAgent`・`DisableForWorkRepository`)だけで変わる。HTTP から来る `appproject.Service` の `AddParticipant`・`RemoveParticipant`・`TransferOwner` は、相手がサービスアカウントなら `ErrForbidden`(`project.RequireManualChange`)。サービスアカウントはチームにも入れない(`appteam.Service.PutMember` が `ErrForbidden`。`team.RequireManualMember`)。タスクの担当者にもできない(`apptask.Service` の担当者の確かめ(`loadRefs`)が、いない人と同じ unknown assignee の `ErrValidation` にする。人に戻す `HandBack` の連絡先は人なので変わらない)。通知も受け取らない(`appnotification.Notifier` が宛先と購読から外す。誰も読まない通知をためない)。
- `RemoveUserFromAll`: メンバー削除のフック(`MemberRemovedHook`)の中だけで呼ぶ。
- `HasPendingInvitation`: `Scope` を作った後の `Service.Invite` の中だけで呼ぶ。
- `appproject.Repository.Find`: `ProjectScope` を作るための読み取り。`WorkspaceScope` のワークスペースで絞るだけで、可視性は Service が `RoleFor` で判定する。`apptask.Service` も、`ProjectScope` を作った後でだけ、タスクのキー(プロジェクトのキー)と担当者の可視性(参加者)を求めるのに使う。`appnotification.Notifier` も、呼び出し元が `ProjectScope` を作った後でだけ、通知の宛先がプロジェクトを見られるかを求めるのに使う。
- `appproject.Repository.OwnedBy` と `RemoveUserParticipant`: メンバー削除のフック(`appproject.MemberRemovalHook`)の中だけで呼ぶ。
- `appproject.Repository.RemoveAgentParticipant`: メンバー削除のフック(`appproject.MemberRemovalHook`)の中だけで呼ぶ。エージェントを消す `appagent.Service.Delete` が、権限を確かめた同じトランザクションの中でフックを動かす。
- `appproject.Agents.Exists`: 参加者に足すエージェントがそのワークスペースのものかを調べる読み取り。`appproject.Service` の `participantExists` だけが呼び、ワークスペースは呼び出し元が作った `WorkspaceScope` から取る。
- `appproject.Repository.RemoveTeamParticipant` と `apptask.Repository.RemoveTeamAssignee`: チーム削除のフック(`appteam.TeamDeletedHook`)の中だけで呼ぶ。
- `apptask.Repository.AppendActivity`: 履歴の行を足すだけの書き込み(読み取りはしない)。`ProjectScope` を作ってタスクを変えたのと同じトランザクションの中で、`Service` だけが呼ぶ。
- `apptask.Repository.CreateRelation`: 関連の行を足すだけの書き込み(ワークスペースは `task.Relation` が持つ)。両方のタスクを `LockForRelation(ps, ...)` で押さえた同じトランザクションの中で、`Service` だけが呼ぶ。複製(`Service.Clone`)では、元を `FindShared(ps, ...)` か `LockPair(ps, ...)` で押さえ、複製を `Create(ps, ...)` で保存した同じトランザクションの中で呼ぶ。子タスクの一括の作成(`Service.CreateSubtasksAsAgent`)では、両方のタスクを `Create(ps, ...)` で保存した同じトランザクションの中で呼ぶ。
- `appcomment.Repository.Create`: コメントの行を足すだけの書き込み(ワークスペースとタスクは `comment.Comment` が持つ)。タスクの行を `FindShared(ps, ...)` で押さえた同じトランザクションの中で、`Service` だけが呼ぶ。
- `appattachment.Repository.Create`: 添付の行を足すだけの書き込み(ワークスペースとタスクは `attachment.Attachment` が持つ)。タスクを `FindShared` で押さえ `ProjectScope` を作り直した同じトランザクションの中で、`Service` だけが呼ぶ。
- `appnotification.Repository.Subscribe`: 購読の行を足すだけの書き込み(既にあれば何もしない)。タスクの行を押さえ、`ProjectScope` で可視性を確かめた同じトランザクションの中で、`Notifier`(apptask・appcomment から)と `Service` だけが呼ぶ。
- `appnotification.Repository.Insert`: 通知の行を足すだけの書き込み(ワークスペースとタスクは `notification.Notification` が持つ)。タスク(とコメント)を変えたのと同じトランザクションの中で、`Notifier` だけが呼ぶ。
- `appnotification.Repository.RemoveUser`: メンバー削除のフック(`appnotification.MemberRemovalHook`)の中だけで呼ぶ。
- `apptask.Repository.ListBlockers`: 可視性の例外。タスク id をブロックしているタスクを、相手がスコープの行為者に見えなくても(アーカイブ済みのプロジェクトでも)返す(見えない前提を黙って通さないため)。行はロックしない。`Service.OpenBlockersAsAgent` だけが呼び、ほかのプロジェクトのタスクは件数にしてから返す(キー・タイトル・ステータスの名前は同じプロジェクトのものだけ)。
- `apptask.Repository.ImportedIssues`: 可視性の例外。GitHub のリポジトリの Issue から取り込み済みのタスクを、行為者が見られないプロジェクトのものも(取り込み済みの印のため)返す。ただし `Visible` を偽にして `Task`・`Key` はゼロ値にし、存在しか漏らさない。スコープのワークスペースの行だけを読む。
- `apptask.Repository.AddAlias`: 移す前のタスクの ID(プロジェクトと番号)を旧 ID として足すだけの書き込み。タスクを `Move(from, to, ...)` で移したのと同じトランザクションの中で、`Service` だけが呼ぶ。読むときは `FindByKey` が今のタスクのプロジェクトで可視性を確かめる。

- `apprule.Repository` の `AppendRun`・`MarkProcessed`・`PurgeRuns`・`PurgeProcessed`・`EnabledWorkspaceRules`・`EnabledProjectRules`: worker の Engine と掃除だけが呼ぶ。出来事を処理するときは主体が無くスコープを作れないので、生のワークスペース ID(と出来事 ID)を受ける。読んだルールや記録は利用者に返さない。
- `apprule.Repository` の `InsertSeed`・`WorkspacesMissingSeed`: 既定のルールを入れる `apprule.Seeder` だけが呼ぶ(ワークスペースを作るトランザクションの中の `WorkspaceCreatedHook` と、worker の起動時の `Backfill`)。

- `appgithub.Repository` の `CreateAppIntent`・`FindAppIntent`・`TakeAppIntent`: App の登録の intent は利用者本人の記録。`FindAppIntent` は GitHub からの戻り(どのワークスペースかまだ分からない)で本人の ID と state だけで読む。読んだ後に、intent のワークスペースで Service が権限を確かめる。`CreateAppIntent` は `Scope` で権限を確かめた後の、行を足すだけの書き込み。
- `appgithub.Repository` の `SaveApp`・`FindApp`・`DeleteApp`: App の登録・削除と連携の様子の読み取り。`DeleteApp` は実装用だけを消し、レビュー用の登録は残す(実装用が無いか持ち主が違う間は使わない)。Service がそのワークスペースの `Scope` を作って権限を確かめた後(登録は同じトランザクションの中で確かめ直した後)だけ呼ぶ。`FindApp` は `ResolveRepository` も呼ぶ(スコープを持たないが、呼び出し元は `PermProjectManage` を確かめた後の `appproject.WorkRepoService` と、agent の `appagentrun.Tools`(登録していない、タスクに紐づいた PR のリポジトリのインストールを引く。エージェントのスコープで紐づいた PR を読んだ後)だけ)。`Service.HasInstallation`・`ResolveRepositoryByID`・`OpenIssues`・`Issue`・`InstallationForRepository` も呼ぶ(下の項目)。封じた秘密は利用者に返さない。`Sealer`(秘密を封じる・開ける)のインターフェースは appgithub、実装は `infra/secretbox`、組み立ては cmd。
- `appgithub.Repository` の `FindReviewerApp`・`DeleteReviewerApp`: レビュー用の App の登録の読み取りと削除。Service がそのワークスペースの `Scope` を作って権限を確かめた後だけ呼ぶ。封じた秘密は利用者に返さない。例外として、`FindReviewerApp`(と持ち主を引く `FindApp`)は `Service.ReviewerForRepository`・`AppBots`・`ReviewerBot`(agent のエージェントの道具とレビューの流れ。道具で呼ぶのは、`ReviewerForRepository` と `AppBots` が `submit_review`、`ReviewerBot` が `read_pull_request` だけ。主体が無くスコープを作れない)も、run のワークスペースで `Scope` なしに呼ぶ。返した API・値を利用者に返さない。`FindReviewerApp` は `Service.HasReviewerApp` も呼ぶ(`appagentrun.Service` が、自動レビューの設定を読み書くとき、メンバーのスコープで権限を確かめた後に、そのワークスペースで呼ぶ。GitHub は呼ばず、登録の有無だけを返す)。
- `appgithub.Repository.LockAppShared`: 実装用の App の行を FOR SHARE で読む。レビュー用の App を保存するトランザクションの最初に、実装用の App があることと持ち主が同じことを確かめ、保存するまで実装用を替えさせないためだけに、Service(`CompleteAppManifest` と既存の App の登録の `RegisterExistingApp`)がそのワークスペース(`CompleteAppManifest` は intent のワークスペース)の `Scope` で権限を確かめた後に呼ぶ(同じトランザクションの中で、保存の前に権限を確かめ直す)。読んだ値は利用者に返さない。
- `appgithub.Repository.AppIDRegistered`: App の登録(既存の App の登録)の前に、Service がそのワークスペースの `Scope` で権限を確かめた後だけ呼ぶ。ワークスペースをまたいで同じ App の重複を見るため、生の App ID で読む。真偽だけを返し、どのワークスペースかは返さない。
- `appgithub.Repository` の `FindAppForUpdate`・`UpdateApp`: 鍵の入れ替えで、Service が `Scope` で権限を確かめた同じトランザクションの中でだけ呼ぶ。
- `appgithub.Repository` の `FindAppByRegistration`・`ListApps`: Webhook の受け口(URL の登録 ID。ワークスペースはまだ分からない)と、worker の取り込み・ポーリング(主体が無くスコープを作れない)だけが呼ぶ。Webhook の受け口は secret で署名を確かめるだけで、ほかの読んだ値を利用者に返さない。
- `appgithub.Repository` の `FindInstallation`・`SaveInstallation`・`DeleteInstallation`・`ReplaceInstallations`: Webhook の `installation` の取り込みと取り込みの前段の確かめ(worker)と、連携の様子の読み取りの前の同期(Service が `Scope` で権限を確かめた後)と、ポーリングの始めの同期(worker)だけが呼ぶ。App の登録で絞り、記録するのは App の持ち主のインストールだけ。`FindInstallation` は `Service.HasInstallation` も呼ぶ(下の項目)。
- `appgithub.Repository` の `FindPullRequestForUpdate`・`SavePullRequest`・`Reviews`・`SaveReviews`・`SaveCheck`・`ChecksFor`・`PullRequestsWithHead`・`LinkedTaskIDs`・`Link`・`SetLinkKind`・`IsUnlinked`・`ClearUnlink`・`RequestComment`: 配信の取り込み(worker。主体が無くスコープを作れない。配信のワークスペースで絞る)と、手動の紐づけ(Service がタスクを `ProjectScope` で押さえた同じトランザクションの中。`LinkByURL` と、保存済みの PR を紐づける `LinkStored`)だけが呼ぶ。例外として、worker の自動修正の処理(`appautofix.AutofixProcessor`)が、依頼の PR に紐づいたタスクを探すのに `LinkedTaskIDs` を、依頼の head の commit status を読むのに `ChecksFor` を、依頼のワークスペースの PR で呼ぶ(主体が無くスコープを作れない)。読んだ値を利用者に返さない。PR・レビュー・CI・紐づけはワークスペースごとに持つ(同じリポジトリの同じ PR でも、ワークスペースが違えば別の行)。
- `apptask.ProjectReader.FindIDByKey`(プロジェクトの Repository): ワークスペースの、今のキーのプロジェクトの ID を読む。`apptask.Service.FindForPullRequest`(取り込み)だけが呼び、見つけたプロジェクトは `AutomationScope` で確かめ直す。可視性は見ない。
- `appgithub.Repository` の `PolledInstallations`・`MarkInstallationPolled`・`OpenPullRequestRepositories`: worker のポーリング(主体が無くスコープを作れない)だけが呼ぶ(`PolledInstallations` は、worker の `Commenter` と `Service.InstallationForRepository` も、PR のリポジトリの owner のインストールを引くのに呼ぶ)。App の登録(またはその App のワークスペース)で絞り、読んだ値を利用者に返さない。
- `appgithub.Repository` の `EnqueueAutomation`・`ReadyAutomation`・`FindAutomationForUpdate`・`SaveAutomation`: 自動化の依頼の表(`automation_requests`)。`EnqueueAutomation` は配信の取り込み(worker の `Ingestor`。主体が無くスコープを作れない)が、配信のワークスペースの PR の CI を保存した同じトランザクションの中で、依頼の行を足すためだけに呼ぶ(ワークスペースは依頼が持つ。同じ PR・SHA・種類は 1 件で、ぶつかれば何もしない)。`ReadyAutomation`・`FindAutomationForUpdate`・`SaveAutomation` は worker の依頼の処理(`appautofix.AutofixProcessor`。主体が無くスコープを作れない)だけが呼ぶ。依頼の処理は、依頼の PR を読むのに `FindPullRequest` も呼ぶ。読んだ値を利用者に返さない。
- `appproject.AutofixService.AutofixSettingsFor`: `TargetFor` の設定だけを返す(`appgithub` は `appproject` を import できないので、`appgithub.AutofixTargets` をドメインの型で満たす)。worker の `appgithub.Ingestor`(キーの無い PR を保存するかと、自動修正の依頼を積むかの判定)と `appgithub.Poller`(保存の無いキーの無い PR を読むかの判定)だけが呼ぶ。
- `appgithub.Repository` の `InsertDelivery`・`ReadyDeliveries`・`MarkDeliveryProcessed`・`MarkDeliveryFailed`・`PurgeDeliveries`・`PurgeChecks`: 受信の箱。Webhook の受け口(App の secret で署名を確かめた後)と、worker の取り込み・ポーリング・掃除だけが呼ぶ。
- `appgithub.Repository.PurgeAppIntents`: worker の掃除(`Ingestor.Purge`)だけが呼ぶ。利用者をまたいで失効した intent を消し、読んだ値を返さない。
- `appgithub.Repository.PurgeAutomation`: worker の掃除(`Ingestor.Purge`)だけが呼ぶ。ワークスペースをまたいで、済み・見送りにしてから 30 日を過ぎた自動化の依頼(`automation_requests`)を消し(待ちの依頼は消さない)、読んだ値を返さない。
- `appagent.Repository` の `Create`・`Update`・`Delete`・`Find`・`List`: エージェントの読み書き。Service がそのワークスペースの `Scope` を作って権限を確かめた後(更新系は同じトランザクションの中)だけ呼ぶ。`Find` は `appagentrun.Dispatcher`(`AgentFinder`)も、メンションを書いた人の `ProjectScope` のワークスペース(タスクのワークスペース)で呼ぶ(別のワークスペースのエージェントは無いものとして飛ばす。`StartAutomation` は、worker の自動修正の処理がサービスアカウントのスコープでタスクを用意した後に、そのタスクのワークスペースで設定のエージェントを引く)。`appagentrun.Service.UpdateReviewSettings`(`AgentFinder`)も、管理者のスコープで権限を確かめた後に、そのワークスペースで、レビュー役に選ぶエージェントがあるかを確かめるのに呼ぶ(別のワークスペースのエージェントは `ErrValidation`)。`appproject.AutofixService`(`AgentFinder`)も、行為者の `ProjectScope` で見られるかを確かめた後に、そのワークスペースで、自動修正の設定のエージェントがあってプロジェクトを見られるか(`Project.VisibleTo`)を確かめるのに呼ぶ(無ければ、`Update` は `ErrValidation`、`Get` と `TargetFor` は警告。`TargetFor` は主体を持たない worker のために、サービスアカウントのスコープで読んだプロジェクトで確かめる)。agent の `appagentrun.Executor`(`AgentFinder`)も、run のワークスペースで run のエージェントの名前と指示文を、流れのワークスペースで `WatchFlows` が次に動かすエージェントを読むのに呼ぶ(主体を持たずにスコープを作れない)。エージェントのメンバーの行は `Create`・`Delete` だけが書く(`WorkspaceRepository.Save` は人のメンバーの行だけを書く)。
- `appagentrun.Repository` の `CreateOrAppend`: run(と依頼)の行を足すだけの書き込み(ワークスペース・タスクは `agentrun.Run` が持つ)。メンションを書いた人の `ProjectScope` でタスク・コメントを書いたのと同じトランザクションの中で、`Dispatcher` だけが呼ぶ。
- `appagentrun.Repository` の `FindForUpdate`・`Find`・`Save`・`Ready`・`Steps`・`AppendStep`・`ToolResults`・`SaveToolResult`・`PendingInputs`・`ConsumeInputs`・`Settings`・`MonthlyUsage`・`AddMonthlyUsage`・`WaitingCI`: 生の run の ID(とワークスペース ID)で読み書きする(`WaitingCI` は ID を受けず、全ワークスペースの CI 待ちの run を読む)。どれも agent の `Executor` が呼ぶ(agent は主体を持たずにスコープを作れない。`WaitingCI` は `Executor.WatchCI` が呼ぶ)。ほかに呼ぶのは次だけ。agent の `Sweeper` は `Find` を、作業場所(サンドボックス)の run が終わったか・確認待ちか・無いかを見て消すのにだけ呼ぶ。agent の `Tools` は `FindForUpdate`・`Save` を、`clone_repository` で run が扱うインストールを決める(`Run.BindInstallation`)のにだけ、`FindForUpdate` を、`push_branch` で run のインストールを確かめて push の権利を取る(`ClaimPush`)前に run の行を押さえるのにだけ、`FindForUpdate`・`Save` を、`push_branch` がブランチの先頭を動かした後に run の最後の CI 待ちの結果を消す(`Run.Pushed`。ブランチの記録 `SaveBranch` と同じトランザクションで、run の行を先に押さえる)のにだけ、`Find` を、`create_pull_request` で run のインストールを確かめるのと `wait_for_ci` で run の今のインストールと CI の失敗の回数を読むのにだけ、run の ID で呼ぶ。`Dispatcher` は `Settings` を、メンションを書いた人の `ProjectScope` でタスク・コメントを書いたのと同じトランザクションの中で、そのタスクのワークスペースで呼ぶ(`StartAutomation` は、worker の自動修正の処理がサービスアカウントのスコープでタスクを用意したのと同じトランザクションの中で呼ぶ)。`Dispatcher` は同じトランザクションの中で、`FindForUpdate` を、質問の run と依頼を足した run を押さえて今の状態を読むのに、`Save`・`SaveToolResult` を、確認待ちの run を再開するのに呼び、`Save` は、消すタスクの確認待ちの run を中止にするのにも呼ぶ。`Service.Cancel` は `FindForUpdate`・`Save` を、run のタスクの `ProjectScope` で `PermTaskWrite` を確かめ、タスクを `FOR SHARE` で押さえた後に呼ぶ。`Service.ApproveProposal` も `FindForUpdate`・`Save` を、同じに確かめて子タスクを作った(タスクは `FOR UPDATE` で押さえた)後に呼ぶ。`Service.Settings`・`UpdateSettings`・`ReviewSettings`・`UpdateReviewSettings` は `Settings`(と `Settings`・`MonthlyUsage`)を、メンバーのスコープで権限を確かめた後に、そのスコープのワークスペースで呼ぶ。`Service.CancelReviewFlow` は `FlowForUpdate`・`SaveFlow` を、`FlowInScope` で流れを見つけて権限を確かめ、タスクを `FOR SHARE` で押さえた後に呼ぶ。会話の中身を利用者に返さない。
- `appagentrun.TaskProjectFinder.CurrentProject` と `appagent.TaskLocator.CurrentProject`(タスクの Repository): 生のワークスペース ID とタスクの ID で、可視性で絞らずにタスクの今のプロジェクトを読む。agent の `appagentrun.Executor` と `appagent.Service.Delete`(run の中止)が、run の変化の SSE の合図の宛先を決めるのと、`Executor.step` で依頼者が書けなくなったとき・`Executor.WatchFlows` がレビューの流れを進めるときにタスクが消されたか(`ErrNotFound`)を見分けるのにだけ呼ぶ(配信先は合図を受けた側が、そのプロジェクトを読める人に絞る)。タスクが無ければ合図を出さない。読んだ値を利用者に返さない。
- `appagentrun.Repository` の `ClaimPush`・`Branches`・`SaveBranch`: run のタスクの ID と生の run の ID で、push の権利と run が push したブランチを読み書きする。agent の `appagentrun.Executor` と `Tools` だけが呼ぶ(agent は主体を持たずにスコープを作れない)。読んだ値を利用者に返さない。
- `appagentrun.Repository.FindInScope`: ワークスペースのスコープを受けるが、プロジェクトの可視性では絞らない(別のワークスペースの run は `ErrNotFound`)。`Service` の `Cancel` と `ApproveProposal` だけが呼び、run のタスクの `ProjectScope`(`TaskLocator.Locate` が見えるプロジェクトだけを返し、`LockedProjectScope` で `PermTaskWrite` を確かめる)で見られるかを確かめ直す。見えないプロジェクトの run は `ErrNotFound`。
- `appagentrun.Repository` の `SaveQuestion`・`QuestionByComment`・`ApproveQuestion`・`AppendInput`・`LockWaitingReply`・`ReleasePush`: 確認待ち(run がタスクに質問して返事を待つ)を扱うために、生の run・タスク・コメントの ID で読み書きする。`SaveQuestion`・`ReleasePush` は agent の `Executor` だけが、質問をコメントに書いて run を確認待ちにするトランザクション(`Executor.waitForReply`)の中で呼ぶ(agent は主体を持たずにスコープを作れない)。`AppendInput` は `Dispatcher.Commented` だけが、`appcomment.Service.Create` が書いた人の `ProjectScope` で権限を確かめてコメントを書いたのと同じトランザクションの中で呼ぶ。`QuestionByComment` は `Dispatcher` が、書いた人の `ProjectScope` で権限を確かめてタスク・コメントを書いたのと同じトランザクションの中で、返信先の質問(`Commented`。行を押さえず、run が返信のタスクのものかは押さえた run で確かめる)と、再開する run が待っている質問(`Commented`・`Mentioned`。押さえた run のワークスペースと待ち先のコメントで引く)を読むのに呼び、ほかに `Service.ApproveProposal` だけが、承認する人の権限(タスクの編集)を確かめた後に、承認する提案を読むのに呼ぶ。`LockWaitingReply` は `Dispatcher.TaskDeleted` だけが、`apptask.Service.Delete` が権限を確かめてタスクを `FOR UPDATE` で押さえた同じトランザクションの中で呼ぶ。`AppendInput` と `ReleasePush` は run の行(`FOR UPDATE`)を押さえた後に呼ぶ。`ApproveQuestion` は、`Service.ApproveProposal` だけが、承認する人の権限(タスクの編集)を確かめて子タスクを作った同じトランザクションの中で呼ぶ。`QuestionByComment` が返す質問は、呼び出し元が権限を確かめた後に限って利用者に返してよい。
- `appagentrun.Repository.CreateRun` の自動化の呼び出し元: `appagentrun.Dispatcher.StartAutomation` が、worker の自動修正の処理(`appautofix.AutofixProcessor`)の、サービスアカウントのスコープでタスクを用意した同じトランザクションの中で、メンションの無い自動化の run(`agentrun.NewAutomated`。依頼者はサービスアカウント、出どころは `SourceAutomation`、依頼文は PR の番号と URL だけの固定の文)を立てる(同じタスク・エージェントの終わっていない run があれば `ErrConflict` でトランザクションごと巻き戻す)。agent の流れの見回り(`Executor.startFlowRun`)も、自動化の run が始めたレビューの流れの次の run(レビューと指摘の修正)を、流れを始めた run の自動化の印を引き継いで(`ReviewFlow.NewRun`。依頼者は流れの依頼者のサービスアカウント、出どころは `SourceReviewRequest`・`SourceReviewFindings`)立てる(同じタスク・エージェントの終わっていない run があれば立てずに `false`)。
- `appautofix.RunState` の `HasActiveRunForTask`・`HasActiveAutomatedRun`・`HasActiveFlowForTask`・`TakenOverByHuman`(infra/db の `AgentRunRepository`): 生のタスク ID・ワークスペース ID・GitHub のリポジトリ ID で、終わっていない run とレビューの流れを押さえずに数え、タスクの run と流れの終わり方と run の依頼の書き手を押さえずに読む。worker の自動修正の処理だけが、依頼の PR のタスクで(エージェントを問わず)run が動いているかと、レビューの流れが動いているか(流れが CI やレビュー役を待つ間は run が無い)と、人が引き取ったか(人の依頼の run が 1 つでもある・自動化の run に依頼者(サービスアカウント)でない人が依頼を足した(動いている自動化の run を人がメンションした)・最後の自動化の run か最後のレビューの流れが人の中止で終わった。人に戻した印は付けずに、依頼を見送るのに使う)と、依頼のワークスペースで同じリポジトリの PR に紐づいたタスクに自動化の run が動いているか、自動化の run が始めたレビューの流れが終わっていないか(1 リポジトリにつき 1 件)を見るのに呼ぶ(主体が無くスコープを作れない)。読んだ値を利用者に返さない。
- `appgithub.Service.InstallationForRepository`: 生のワークスペース ID で `appgithub.Repository` の `FindApp`・`PolledInstallations` を読み、権限を確かめずに、PR のリポジトリの owner のインストールの ID を返す。worker の自動修正の処理だけが、依頼のワークスペースで、GitHub を読むインストールを決めるのに呼ぶ(作業リポジトリの登録のインストールは古いことがあるため)。読んだ値を利用者に返さない。
- `appagentrun.Repository` の `CreateFlow`・`FlowForUpdate`・`FindFlow`・`SaveFlow`・`ActiveFlows`・`ActiveFlowsForTask`・`CreateRun`・`HasActiveRun`・`SavePullRequest`・`PullRequestsByRun`・`PullRequestsByTask`・`CutBranches`・`PushedPullRequestBranches`・`SaveRunReview`・`RunReviews`・`ReviewsByFlow`: 自動のレビューの流れと、run が出した PR・書いたレビューを、生の流れ・run・タスク・ワークスペースの ID で読み書きする(agent は主体を持たずにスコープを作れない)。agent の `appagentrun.Executor` が、流れを始める・終える・見回るトランザクション(`ActiveFlowsForTask`・`FlowForUpdate` は run の行の後に押さえる)と、流れの run を立てるとき(`CreateRun`。同じタスク・エージェントの終わっていない run があれば何もせず `false`)に呼ぶ。トランザクションの外では、人の頼んだレビューで見る PR を決めるのに `PullRequestsByTask`・`CutBranches`・`PushedPullRequestBranches`(run が push した既存の PR のブランチ。自動化の run が直した Renovate の PR を見るため。push した run を `Find` で読み、人の依頼の run の分は除く。と、PR を出した・直した run を読む `Find`)を、run のタスクとワークスペースで、流れの中の run の終わりのコメントの文を決めるのに `FindFlow`・`RunReviews`(と `Branches`、宛て先を決めるために流れを始めた run を読む `Find`)を、run の ID と流れで呼ぶ(流れの見回りが流れを終えるコメントの宛て先と、流れの次の run を自動化の run にするかを決めるのにも、流れを始めた run を `Find` で読む)。流れの見回り(`Executor.WatchFlows`)は、トランザクションの外で、全ワークスペースの終わっていない流れを `ActiveFlows` で読み、流れの ID で `ReviewsByFlow`(次の run の依頼の文に入れる前のレビュー)を、流れの run の ID で `Find` を、流れのワークスペースで `Settings` を、流れのタスクと次のエージェントで `HasActiveRun`(塞がっているか)を呼ぶ。`appagentrun.Tools` は `SaveRunReview`・`RunReviews`・`FindFlow` を `submit_review` で、`SavePullRequest` を `create_pull_request` で、run の ID で呼ぶ(`FindFlow` は押さえずに読み、`submit_review` が run の流れを読むのに使う)。読んだ値を利用者に返さない。
- `appagentrun.Repository` の `FlowsForTask`・`FlowInScope`・`SaveReviewSettings`: スコープを受ける。`FlowsForTask` は run のタスクの `ProjectScope`、`FlowInScope` と `SaveReviewSettings` はメンバーの `WorkspaceScope` で、`Service` が権限を確かめた後だけ呼ぶ(別のワークスペースの流れは `ErrNotFound`)。`Service.ReviewFlows` が `FlowsForTask`、`Service.UpdateReviewSettings` が `SaveReviewSettings` を呼び、`Service.CancelReviewFlow` が `FlowInScope` を呼ぶ。`Service.CancelReviewFlow` は生の流れの ID を受ける `FlowForUpdate`・`SaveFlow` も、`FlowInScope` で流れを見つけ、流れのタスクの `ProjectScope`(`LockedProjectScope`)で `PermTaskWrite` を確かめ、タスクを `FOR SHARE` で押さえた後に、同じトランザクションの中で呼ぶ(`FlowForUpdate` で読み直した流れが待っていなければ `ErrConflict`)。`Service.ReviewSettings`・`UpdateReviewSettings` は `Settings` も、メンバーのスコープで権限を確かめた後に、そのスコープのワークスペースで呼ぶ。
- `appagentrun.Repository.ClearReviewer`: ワークスペースのレビュー役が指定のエージェントのときだけ「なし」にする。エージェントを消す `appagent.Service.Delete` が、権限を確かめた同じトランザクションの中で、`CancelActiveForAgent` を呼ぶ所(`cancelRuns`)の先頭で呼ぶ。
- `appagentrun.Repository.CancelActiveForAgent`: エージェントを消す `appagent.Service.Delete` が、権限を確かめた同じトランザクションの中で動かすフックだけが呼ぶ。
- `appagentrun.NameResolver.Names`: 人・エージェントの表示名とチームの名前を、生のワークスペース ID で引く。agent の `Executor` と `Tools` が、エージェントのスコープ(`*AsAgent`)で読んだタスクとコメントの本文のメンションと書き手を表示名にするのと、`Executor` がレビューの流れのコメントに実装役とレビュー役の表示名を入れ、モデルの応答のメンションを表示名にする(通知させない)ためだけに呼ぶ(agent は主体を持たずにスコープを作れない)。人はそのワークスペースのメンバー、エージェントとチームはそのワークスペースのものだけを引き、それ以外は返さない。
- `appproject.WorkRepoRepository.ListForWorker`: プロジェクトの作業するリポジトリを、生のワークスペース ID とプロジェクト ID で読む。主体を持たない agent(3-A3 のエージェントの作業)がスコープを作れないため。`appproject.WorkRepoService.WorkRepositoriesFor` と、`appproject.AutofixService.TargetFor`(主体を持たない worker が、オンの設定の作業リポジトリを引く)だけが呼び、読んだ値を利用者に返さない。
- `appproject.WorkRepoRepository.RelinkForWorker`: 作業するリポジトリの登録のインストールと名前を、生のワークスペース ID で、読んだときのインストールのままのときだけ上書きする。`appproject.WorkRepoService.Relink` だけが呼ぶ。`Relink` は、agent の `appagentrun.Tools` が登録したリポジトリを使うとき(`targetRepo`)だけが、run のワークスペースとプロジェクトで `WorkRepositoriesFor` から読んだ登録に呼ぶ(App を作り直した・入れ直した後に、今のインストールへつなぎ直す。agent は主体を持たずにスコープを作れない)。返した値を利用者に返さない。
- `appgithub.Service` の `HasInstallation`・`ResolveRepositoryByID`: 生のワークスペース ID で `appgithub.Repository` の `FindApp`(と、`HasInstallation` は `FindInstallation`)を読み、権限を確かめずに、インストールが今の実装用の App のものとして記録されているかと、App で見えるリポジトリを GitHub の ID で返す。`appproject.WorkRepoService.Relink` が run のワークスペースで呼ぶほか、同じ Service の `OpenIssues`・`Issue` が、登録のインストールが古いときに今のインストールと名前を引くのに呼ぶ(登録は書き換えない)。読んだ値を利用者に返さない。
- `appgithub.Service` の `OpenIssues`・`Issue`: 生のワークスペース ID で `appgithub.Repository.FindApp` を読み、権限を確かめずに、作業するリポジトリの開いている Issue の一覧と Issue 1 件を GitHub から読む(登録のインストールが今の App のものとして記録されていなければ、`HasInstallation`・`ResolveRepositoryByID` で今のインストールと名前を引いて読む)。`apptask.Service` の `ListIssues`・`ImportIssue` だけが、作業するリポジトリのプロジェクトの `ProjectScope` で `PermTaskWrite` を確かめ、作業するリポジトリをそのスコープで読んだ後に、トランザクションの外で呼ぶ(作業するリポジトリを登録した時点で、そのプロジェクトのタスクを書ける人にはリポジトリの中身を見せることになっているので、Issue を見せても範囲は広がらない)。読んだ Issue は、権限を確かめた行為者にだけ返す。
- `appgithub.Service.APIForWorkspace`: 生のワークスペース ID でそのワークスペースの App を読み、権限を確かめずに GitHub の API を返す。worker の自動修正の処理(`appautofix.AutofixProcessor`)も、依頼のワークスペースで、依頼の PR の今の head・check run・Actions のジョブと、既定のブランチの最新のコミットのチェックを読むのに呼ぶ。主体を持たずスコープを作れない agent のエージェントの道具(clone・push・PR の作成・紐づいた PR と CI のジョブのログの読み取り・CI を待つブランチの先頭と開いている PR の確かめ)と `Executor.WatchCI`(CI 待ちの SHA の CI を読む)、`Executor.manualFlow`(人の頼んだレビューで見る PR の今の head を読む)、`Executor.WatchFlows`(流れの PR の今の head と CI を読む。流れのワークスペースで呼ぶ)だけが、run のワークスペースで呼ぶ。返した API と読んだ値を利用者に返さない。

例外を増やすときは理由を Repository の doc コメントに書く。

自動化の経路は、主体(人・エージェント)を持たないスコープで書く例外である。worker の `apprule`(ルール)と `appgithub.Ingestor`(GitHub の配信の取り込み)だけが呼ぶ(読むだけの `FindForPullRequest` は、下に書くとおり `appagentrun.Tools` も呼ぶ)。

- `appproject.Service.AutomationScope`: ワークスペースの行を `FOR SHARE` で押さえ、プロジェクトがあれば `access.GrantAutomation` のスコープ(ワークスペースの役割 member・プロジェクトの役割 participant 相当で、`IsAutomation()` が真)を返す。`GrantAutomation` を呼んでよいのはここだけ。主体を持たないので可視性(`visibleProjectIDs`・`RoleFor`)では絞らず、そのプロジェクトの中だけで動く。トランザクションの中で呼ぶ。
- `apptask.Service` の `FindForPullRequest`・`RecordPullRequestLink`・`RecordPullRequestOccurrence`: GitHub の配信の取り込み(worker の `appgithub.Ingestor`)が、配信のワークスペースのどのプロジェクトのタスクもキー(プロジェクトの今のキー)で `AutomationScope` のスコープで探し、紐づけの履歴(行為者 `activity.ByGitHub`)と PR の出来事(段数 0)を書く。タスクが無い・移されたときは探しても見つからず、出来事は書かない。`FindForPullRequest` は、agent の `appagentrun.Tools` の `create_pull_request` も、エージェントが書いた PR のタイトル・本文と、push したブランチ名(この run が記録したもの)で閉じる形のキーが run のタスクでないタスクに当たるか(取り込みがそのタスクを閉じるか)を確かめるためだけに呼ぶ。取り込みと同じ探し方にするため、エージェントの可視性では絞らない。見つけたタスクは読まず、当たったキーを断る理由に挙げるだけにする(キーはエージェントが書いたものか、run のタスクのタイトルから作ったブランチ名のもの)。
- worker の自動修正の処理(`appautofix.AutofixProcessor`)は、`AutomationScope` を使わない worker の書き込みの例外。ワークスペースのサービスアカウント(自動修正の設定がプロジェクトの参加者に入れた人の利用者)を行為者 `actor` にして、人と同じ経路(`apptask.Service` の `Create`・`Get`・`LockShared`・`HandBack`、`appgithub.Service.LinkStored`、`appcomment.Service.Create`)で書き、可視性と権限はサービスアカウントのスコープ(`ProjectScope`)で確かめる。PR のタスクを人が完了か中止にしたか(ステータスの分類)は、サービスアカウントのスコープの `appstatus.Service.List` で読む(終わったタスクには run を立てない)。タスクの本文とコメントにはエージェントのメンションを書かない(メンションから run を立てない)。run は `Dispatcher.StartAutomation` だけで立てる。サービスアカウントは主体を持つので、`AutomationScope` の主体の無い書き込みと違い、プロジェクトから外せば書けなくなる。
- `apptask.Service.ApplyAutomation` と `appcomment.Service.PostAutomation`: `AutomationScope` で作ったスコープでタスクを変える・コメントを書く。履歴・通知・SSE の合図は、人の変更と同じ経路(apptask の `update`、appcomment の `Notifier`)を通し、行為者をルール(`activity.ByRule`)にする。ルールが起こした変更では出来事を送信箱に書かない(`occurrence.Records`。出来事を受けるのは Engine だけなので、ルールの変更でルールが動くことはなく、ルールが自分やほかのルールを動かして変更が続くことは起きない)。デプロイの切り替えで送信箱・JetStream に残った段数 1 以上の出来事(ルールが起こした変更でも出来事を作っていたときのもの)は、Engine が処理済みの印だけを付け、ルールを評価せず記録も残さない(`Occurrence.FromRule`)。タスクが無い・別のプロジェクトへ移されたときは何もせず `(false, nil)`。プロジェクトをまたいで読むメソッド(`Locate`・`LockForRelation` など、`visibleProjectIDs` で絞るもの)は、この経路から呼ばない。

### ロック順

デッドロックを避けるため、複数の行を押さえるときは次の順に取る。

- 招待の承認: 招待(`FOR UPDATE`)→ ワークスペース(`FOR UPDATE`)。
- 全体の順: ワークスペース(`FOR SHARE`。メンバー削除だけ `FOR UPDATE`)→ チーム → カタログ(ステータス → ラベル → プロパティ定義 → マイルストーン。同じ種類は ID 昇順)→ プロジェクト → タスク(複数は ID 昇順)→ コメント → エージェントの run(`FOR UPDATE`。メンションからの作成で複数押さえるときはエージェントの ID 昇順。エージェントの削除は 1 つのエージェントの run を run の ID 昇順)→ レビューの流れ(`FOR UPDATE`。ID 昇順)。
- チームの変更: ワークスペース(`FOR SHARE`)→ チーム(`FOR UPDATE`)。
- チームの削除: ワークスペース(`FOR SHARE`)→ チーム(`FOR UPDATE`)→ フック(参加チームとして持つプロジェクトを ID 昇順に `FOR UPDATE` してから参加者から外す → そのチームが担当するタスクを ID 昇順に `FOR UPDATE` してから担当者から外す)。
- ラベル・マイルストーンの削除: ワークスペース(`FOR SHARE`)→ カタログの行(`FOR UPDATE`)→ それを使うタスクを ID 昇順に `FOR UPDATE` → タスクからの除去(ラベルは付いていた行を消し、マイルストーンはタスクの値を外す)。
- プロジェクトとタスクの変更: トランザクションの最初にワークスペースを `FOR SHARE`(`LockedProjectScope`)→ 本文で参照する行(チーム・カタログ)を `FOR SHARE`(`FindShared*`)→ 対象を `FOR UPDATE` で読む。連番を取る操作(作成・移動)は、タスクの行より先にプロジェクトの行を `FOR UPDATE` で取る。
- 複製: ワークスペース(`FOR SHARE`)→ 元のタスクをロックせずに読む → 元が参照する行(チーム・カタログを `FOR SHARE`。プロパティ定義はワークスペースだけで絞り、使えるか・プロジェクト専用かを問わず `FindSharedManyForClone`)→ プロジェクト(`FOR UPDATE`。連番)→ 元(`FOR SHARE`)、親があれば元と親を ID 昇順に `FOR UPDATE`(`LockPair`)。押さえ直した元の参照(ラベル・担当者・マイルストーン・プロパティの定義・親)が最初に読んだものと違えば `ErrConflict`。
- コメントの作成: ワークスペース(`FOR SHARE`。`LockedProjectScope`)→ タスク(`FOR SHARE`。`FindShared`)→ 返信なら親のコメント(`FOR UPDATE`。読むためだけ)。コメントの編集・削除: ワークスペース(`FOR SHARE`)→ タスク(`FOR SHARE`)→ コメント(`FOR UPDATE`)。タスクの削除・移動はタスクの行を `FOR UPDATE` で押さえるので、コメントの操作と直列になる。コメントの行を押さえる文は tasks を JOIN せず副問い合わせで絞り、タスクの行まで `FOR UPDATE` にしない。
- 添付: ワークスペース(`FOR SHARE`)→ タスク(`FOR SHARE`)→ 添付(`FOR UPDATE`)。タスクの削除は、タスク(`FOR UPDATE`)→ 確認待ちの run(`FOR UPDATE`)→ 添付の行を消す → タスクの行を消す。
- エージェントとしての書き込み(`apptask` の `UpdateAsAgent`・`StartAsAgent`・`HandBackAsAgent`、`appcomment` の `PostAsAgent`・`PostQuestionAsAgent`・`PostProgressAsAgent`): 人の `Update`・コメントの作成と同じ順。ワークスペース(`FOR SHARE`。`LockedAgentProjectScope`)→ 本文で参照する行(`FOR SHARE`)→ タスク(`UpdateAsAgent`・`StartAsAgent`・`HandBackAsAgent` は `FOR UPDATE`、`PostAsAgent`・`PostQuestionAsAgent`・`PostProgressAsAgent` は `FOR SHARE`)。`StartAsAgent` は、足しうる進行中の既定のステータス(`FOR SHARE`)とエージェントをタスクより先に読み、押さえた今のタスクから変える項目を決める。`CreateSubtasksAsAgent` は人の作成と同じく、既定のステータス(`FOR SHARE`)→ プロジェクト(`FOR UPDATE`。連番を子タスクの数だけ)→ 親のタスク(`FOR UPDATE`)。run の行はこれらの後に押さえる(ワークスペース → タスク → コメント → run)。
- エージェントの run を進める(agent の `appagentrun.Executor`): タスク・コメントを変えるトランザクション(run の始め・道具の実行・終わりのコメント)は、タスクの側の操作を先にしてから run の行を `FOR UPDATE` で押さえ、run が終わっていれば(中止されていれば)トランザクションごと巻き戻す。自動化の run を終えて人に戻すときは、タスクを人に戻す(`HandBackAsAgent`。ワークスペース(`FOR SHARE`)→ タスク(`FOR UPDATE`))→ 終わりのコメント(タスクは `FOR SHARE`。もう `FOR UPDATE` で持っている)→ run(`FOR UPDATE`)の順に取る(コメントの後にタスクを `FOR UPDATE` へ上げない)。run を押さえた後に人に戻すか(`Run.NeedsHuman`)を決め直し、文を決めたときと違えば全部を巻き戻してやり直す。追加の依頼は run の行を押さえた後に読む(`CreateOrAppend` も同じ行を押さえてから依頼を足すので、取りこぼさない)。LLM はトランザクションの外で呼ぶ。
- レビューの流れ(agent の `appagentrun.Executor`): 流れの行は、run の行を `FOR UPDATE` で押さえた後に押さえる(ワークスペース → プロジェクト → タスク → コメント → run → 流れ)。人の頼んだレビューの run の始まりは、run → そのタスクの終わっていない流れ(`ActiveFlowsForTask`。ID 昇順に `FOR UPDATE`。superseded で終える)→ 新しい流れの行を足す。流れの中の run の完了は、終わりのコメント → run → 流れ(`FlowForUpdate`)。コメントの文は流れの次の段階で変わるので、先に押さえずに読んだ流れで決め、流れを押さえた後に決め直し、違えば全部を巻き戻してやり直す(3 回まで)。自動化の run が始めた流れが解決しないまま終わるときは、終わりのコメントより先にタスクを人に戻す(`HandBackAsAgent`。タスク → コメント → run → 流れ)。知らせる連絡先と自動修正の設定は、トランザクションの外で、文を決める前に 1 回だけ読む(押さえた後の決め直しにも同じ値を使う)。実装の run の完了で自動の流れを始めるときは、run → そのタスクの終わっていない流れ(`ActiveFlowsForTask`。同じ PR を見ている流れがあれば始めない)→ 新しい流れの行を足す。流れの見回り(`Executor.WatchFlows`)は、次の run の行を足す(`CreateRun`)か終わりのコメントを書いた後に、流れを `FlowForUpdate` で押さえ、見回りが読んだときと違えば全部を巻き戻して次の回に見直す。見回りが自動化の run の始めた流れを解決しないまま終えるときは、終わりのコメントの前に、同じ書き手のエージェントとしてタスクを人に戻す(タスク → コメント → 流れ)。GitHub はどれもトランザクションの外で読む。
- run の CI 待ちへの切り替え(agent の `Executor` が `wait_for_ci` の後に)と再開(`Executor.WatchCI`): run の行(`FOR UPDATE`)だけを押さえる。タスク・コメントは押さえない。再開は同じトランザクションで run を実行中に戻して `wait_for_ci` の結果を保存する。CI 待ちのまま時間の上限を過ぎた run を終えるときは、ほかの終わり方と同じ順(終わりのコメント → run)。GitHub の CI はトランザクションの外で読む。
- run の確認待ちへの切り替え(agent の `Executor` が `ask_question`・`propose_subtasks` の後に): 質問のコメント(`PostQuestionAsAgent`。ワークスペース → タスク)を書いてから run の行(`FOR UPDATE`)を押さえ、最後に push の権利を手放す(`ReleasePush`)。run が実行中でないか、追加の依頼がたまっていれば、コメントごと巻き戻す。
- 確認待ちの run を返事で再開する(`appagentrun.Dispatcher` の `Commented`・`Mentioned`): ワークスペース → タスク → コメント → run。質問したエージェントとメンションされたエージェントを合わせ、エージェントの ID の昇順に 1 つずつ、run の行を `FOR UPDATE` で押さえて(質問の run は `FindForUpdate`、メンションは `CreateOrAppend`)依頼を足し、確認待ちなら再開して、待っていた道具(`ask_question` か `propose_subtasks`)の結果を保存する。push の権利は触らない(再開した run が push するときに取り直す)。
- タスクの削除での確認待ちの run の中止(`apptask.Service.Delete` → `Dispatcher.TaskDeleted`): ワークスペース(`FOR SHARE`)→ タスク(`FOR UPDATE`)→ そのタスクの確認待ちの run をエージェントの ID の昇順に `FOR UPDATE`(`LockWaitingReply`)→ 添付の行とタスクの行を消す。
- push の権利(`appagentrun.Repository.ClaimPush`): run の行(`FOR UPDATE`)の後に、権利の行だけを押さえる(`INSERT ... ON CONFLICT DO UPDATE`)。タスクの行と、権利を持っている別の run の行は押さえない(別の run の状態はロックせずに読む。終わった run は実行中に戻らない)。
- 待っているレビューの流れをやめる(`appagentrun.Service.CancelReviewFlow`): ワークスペース(`FOR SHARE`。`LockedProjectScope`)→ タスク(`FOR SHARE`。`FindShared`)→ 流れ(`FOR UPDATE`。`FlowForUpdate`)。待っている流れには動いている run が無いので、コメントと run は押さえない。コメントは付けない。
- 自動レビューの設定の変更(`appagentrun.Service.UpdateReviewSettings`): ワークスペース(`FOR SHARE`。`LockWorkspaceShared`)→ 設定の行。エージェントの削除(ワークスペースを `FOR UPDATE`)と直列になるので、確かめたレビュー役が、保存の前に消えて残ることが無い。
- run の中止(`appagentrun.Service.Cancel`): ワークスペース(`FOR SHARE`。`LockedProjectScope`)→ タスク(`FOR SHARE`。`FindShared`)→ run(`FOR UPDATE`)。終わっていれば `ErrConflict`。
- 子タスクの提案の承認(`appagentrun.Service.ApproveProposal`): ワークスペース(`FOR SHARE`。`LockedProjectScope`)→ `CreateSubtasksAsAgent`(既定のステータス(`FOR SHARE`)→ プロジェクト(`FOR UPDATE`。連番)→ タスク(`FOR UPDATE`))→ 終わりのコメント(`PostAsAgent`)→ run(`FOR UPDATE`)。run を押さえた後に、まだその提案を待っているかを確かめ直し、違えば(同時の承認・返信・中止)`ErrConflict` で全部を巻き戻す。プロジェクトより先にタスクを押さえない(連番を取る操作と待ち合うため)。
- エージェントの削除の run の中止(`appagent.Service.Delete` → `CancelActiveForAgent`): ワークスペース(`FOR UPDATE`)→ フック → 消すエージェントの実行中の run を run の ID 昇順に `FOR UPDATE`。押さえるのは 1 つのエージェントの run だけで、複数のエージェントの run を押さえる `Dispatcher`(ワークスペースは `FOR SHARE`)とはワークスペースの行で直列になる。
- メンションからの run の作成(`appagentrun.Dispatcher`): タスクの作成・更新とコメントの作成のトランザクションの中で、タスク・コメントを書いた後に呼ぶ。1 つの本文で複数のエージェントをメンションしたら、エージェントの ID(UUID のバイト順)の昇順に、同じタスク・同じエージェントの実行中の run の行を押さえる(`CreateOrAppend`)。別の順でメンションした 2 つの書き込みが互いを待ってデッドロックしないため。
- 通知と購読: タスクやコメントを押さえた後に書く(Notifier はタスク・コメントを保存した後に呼ぶ)。購読の追加・解除の API は、ワークスペース(`FOR SHARE`)→ タスク(`FOR SHARE`。`FindShared`)の後に購読の行を書く。
- ルールの変更: ワークスペース(`FOR SHARE`。プロジェクトの層は `LockedProjectScope`)→ ルール(`FOR UPDATE`。並べ替えは層のルールを ID 昇順に)。カタログ(ステータス・ラベル・プロパティ定義・メンバー・チーム)はロックせずに読む。読んだ後で参照先が消えても、ルールは消さず読むときに壊れている(`Problems`)と判定するので、整合はロックに頼らない。
- ルールの実行(worker の `apprule.Engine`): ワークスペース(`FOR SHARE`。`AutomationScope`)→ 対象のタスク(`FOR UPDATE`)→ 子は ID 昇順。ルールの変更は送信箱の行を書かない。処理済みの印の行は、タスクの行を押さえた後に書く。
- GitHub の配信の取り込み(worker の `appgithub.Ingestor`): ワークスペース(`FOR SHARE`。`LockWorkspaceShared`)→ プルリクエストの行(`FOR UPDATE`)→ 紐づいた・紐づけるタスク(`FOR SHARE`、ID 昇順。`apptask.Service` の `RecordPullRequestLink`・`RecordPullRequestOccurrence`)。手動の紐づけ・外しは、ワークスペース(`FOR SHARE`)→ タスク(`FOR SHARE`)→ プルリクエストの行(`FOR UPDATE`)。タスクはどちらも `FOR SHARE` なので互いを待たない。取り込みは CI を保存した後に、自動化の依頼の行を足す(`INSERT ... ON CONFLICT DO NOTHING`。ほかの行は押さえない)。PR の出来事を作るのは取り込みの 1 本の列だけなので、「すべてマージ済み」の数はタスクの行のロックに頼らない。40P01 は一番外側の `InTx` の再試行で吸収する。
- 自動修正の依頼の処理(worker の `appautofix.AutofixProcessor`): GitHub はトランザクションの外で読む(その前に、DB だけで分かる事実で見送る・待たせるかを、押さえずに読んで決める)。トランザクションの中では、依頼の行(`FOR UPDATE`。`FindAutomationForUpdate`)を最初に押さえ、外で読んだときと同じ回(待ちのままで次の時刻が同じ)でなければ何もしない。PR のタスクを使い回すときは、その後にワークスペース(`FOR SHARE`)→ タスク(`FOR SHARE`。`apptask.Service.LockShared`)の順に押さえて読む。その後は人の操作と同じ順(タスクの作成: ワークスペース → 既定のステータス → プロジェクト(連番)、紐づけ: ワークスペース → タスク(`FOR SHARE`)→ プルリクエストの行(`FOR UPDATE`)、人に戻す: ワークスペース → タスク(`FOR UPDATE`)、コメント、run の行の追加)。依頼の行はほかの操作が押さえないので、先に押さえても待ち合わない。
- 通知の行だけを変える操作(既読・未読・スヌーズ・まとめて既読)は、通知の行だけを押さえる(ワークスペースやタスクは押さえない)。
- ルールの変更の例外: `ApplyAutomation` は、ワークスペース(`FOR SHARE`。`AutomationScope`)→ タスク(`FOR UPDATE`)→ 今のタスクから作った変更で参照する行(チーム・カタログを `FOR SHARE`)の順に取る。参照する行は今のタスクを読むまで決まらないので、全体の順(カタログ → タスク)と逆になる。カタログの行を `FOR UPDATE` で押さえてからタスクを押さえる操作(ラベル・マイルストーン・チームの削除)とぶつかると、まれにデッドロック(40P01)になる。これは worker の一番外側の `InTx` の再試行で吸収する。
- 移動の例外: 親と子を押さえる `ListChildrenForUpdate` は、1 文目で親と子を ID 昇順に押さえた後、1 文目がロックを待つ間に親に付いた子を 2 文目で押さえる。この子は ID の順を外れて押さえることがあるので、まれにデッドロック(40P01)になる。これは `InTx` の再試行で吸収する。
- メンバー削除: ワークスペース(`FOR UPDATE`)→ フック(チームからの除外 → プロジェクトの参加者からの除外。プロジェクトのオーナーなら `ErrConflict` → 購読と通知の削除)。エージェントの削除も同じ順(ワークスペース(`FOR UPDATE`)→ エージェントとメンバーの行を消す → フック → そのエージェントの実行中の run(`FOR UPDATE`。`CancelActiveForAgent` で `agent_deleted` の中止にする))。
- サービスアカウントの用意(`appworkspace.Service.EnsureServiceAccount`): ワークスペース(`FOR SHARE`。呼び出し元がすでに押さえていてもよい)→ 利用者の行を足す(`auth_subject` の `ON CONFLICT DO NOTHING`。足さなければ読み直す)→ メンバーの行を足す(`ON CONFLICT DO NOTHING`)。ワークスペースを `FOR UPDATE` にしないので、`FOR SHARE` を持つ呼び出し元の中で呼んでもロックの格上げにならない。メンバーの全体を書き直す操作(ワークスペースを `FOR UPDATE`)とは直列になる。
- 自動修正の設定の変更(`appproject.AutofixService.Update`): ワークスペース(`FOR SHARE`。`lockedManage`)→ プロジェクト(`FOR UPDATE`。ここで `PermProjectManage` を確かめる)→ 作業リポジトリ(`FOR SHARE`。`FindShared`)→ 設定の行(`FOR UPDATE`)→ サービスアカウントの用意(`EnsureServiceAccount`。利用者・メンバーの行を足す)→ プロジェクトの参加者と設定の行の保存。連絡先の権限は、連絡先の `ProjectScope`(`apptask.Service.CanWrite` と同じ作り方)で確かめる。作業リポジトリの削除(プロジェクト → 作業リポジトリを `FOR UPDATE` → 行を消す → フック `AutofixWorkRepoDeletionHook` で、その登録を指すオンの設定の行をオフにし、参加者からサービスアカウントを外す)とはプロジェクトの行で直列になる。エージェントの削除(ワークスペースを `FOR UPDATE` → フックで設定の行と参加者の行)とはワークスペースの行で直列になる。
- 招待の再送・取り消しにワークスペースのロックを足すときは、招待 → ワークスペースの順にする。逆にすると承認と食い違ってデッドロックする。

子の集合(参加者・担当者・ラベル・関連)は差分で保存する(無くなった行を消し、増えた行を足す)。集合を丸ごと消して入れ直さない。並行するフックが消した行を、消す前に読んだ集合で書き戻さないため。

### トランザクション

- 更新系のユースケースは Service が `app.TxRunner` の `InTx` でトランザクションを張る。1 リクエスト = 1 ユースケース = 1 トランザクション。
- 実装は `infra/db` の `db.Tx`。トランザクションを ctx に載せ、Repository は `conn(ctx, base)` で拾う。
- ctx にすでにトランザクションが載っていれば `InTx` は新しく開かず外側に参加する(コミット・ロールバックは外側が決める)。
- 同時更新が問題になる行は `FindForUpdate(scope)` のようにトランザクション内でロックして読む。
- 一番外側の `InTx` は、デッドロック(40P01)と直列化の失敗(40001)のときに、合わせて 3 回まで `fn` を呼び直す(間は 20ms × 試行回数だけ待つ)。入れ子の `InTx` と、ctx が取り消された後は再試行しない。
- worker の `apprule.Engine` は、ルール 1 つ分の変更を `db.Tx` の `InSavepoint`(SAVEPOINT)で包む。ドメインエラーならそのルールの変更(と、その中で登録した `AfterCommit`)だけを巻き戻して `failed` を記録し、次のルールへ進む。それ以外のエラー(40P01・40001 を含む)は出来事全体を巻き戻し、一番外側の `InTx` の再試行と JetStream の届け直しに任せる。
- worker と agent は、advisory lock のリーダー(`infra/db/lock.go`)で処理を 1 台に絞る。`work` に渡す ctx はロックを持っている間だけ生きる(`tryLead` から戻るときに取り消す)。
- worker は advisory lock のリーダーを 3 つ持つ。送信箱の中継と掃除(`OutboxLeaderKey`。中継は書いた順に送り、送れなければそこで止める。NATS の上限を超えるなど恒久的に送れない行(`outbox.ErrUnsendable`)だけは、ログに残して送信済みにし、飛ばす。飛ばした出来事ではルールが動かない)、GitHub の配信の取り込み(`GitHubIngestLeaderKey`。1 秒ごと。配信を `seq` 順に 1 件ずつ別のトランザクションで処理し、1 時間ごとに配信 7 日・CI の行 30 日・済みか見送りにしてから 30 日の自動化の依頼・失効した intent を消す)、GitHub のポーリング(`GitHubPollLeaderKey`。5 分ごと)。取り込みを 1 台・1 配信ずつにするのは、PR の出来事の作成と「すべてマージ済み」の数え方を Webhook とポーリングの同時の取り込みで崩さないため。
- agent は advisory lock のリーダーを 1 つ持つ。エージェントの run のループ(`AgentRunLeaderKey`。1 秒ごとに `appagentrun.Loop.Tick` が待機・実行中の run を拾い、run ごとの goroutine で `Executor.Run` を呼ぶ。同時に 4 つまで、同じ run は二重に動かさない。`Executor.Run` が失敗を返した run(ctx が終わって戻ったのは数えない)は、続けた回数に応じて 1 秒から倍に 1 分までの間を空けてから拾い直し(その間は同時に動かす枠も取らず、`Ready` からはその数だけ多く受け取って、ほかに拾える run を減らさない)、5 回続いたら `Executor.Abandon` で `internal_error` で終える(終えるのに失敗したら、`Executor.Run` を呼ばずに、バックオフの後に終え直す。手の保存が恒久的に失敗する run が、有償の LLM の呼び出しを繰り返さないため。最後の失敗から 30 分を過ぎた失敗は 1 から数え直す。終え直す印の付いた記録は時間で消さない。数は Loop の手元(メモリ)にだけ持ち、再起動や別の台がリーダーになれば数え直す。同じ台がリーダーを取り直したときも、その間に別の台が run を進めたかもしれないので、リーダーの期間(`Tick` に渡る ctx)が変わったら記録を消して数え直す。リーダーでなくなって戻った `Executor.Run`・`Executor.Abandon` の結果は記録しない)。拾う run は、ワークスペースごとに実行中を先・次に作成順で順位を付け、そのワークスペースの同時実行数(`agent_settings`。無ければ既定の 2)以内のものを、実行中を先 → 順位 → 作成順で選ぶ(ワークスペースの間で公平に拾う)。CI 待ちの run は拾わず同時実行数にも数えない。待機の run は、作業場所の Pod の枠(`SANDBOX_MAX_PODS`。クラスタ全体。作業場所が無ければ 1 台の上限の 4)から、Pod を持ちうる実行中と CI 待ちの run の数を引いた残りの数までだけ、同じ順で拾う(同時実行数で拾えない run は枠の空きを取らない。実行中の run は枠に関わらず拾う)。拾った後にほかの何かが Pod を使っていて割り当て(ResourceQuota)の超過で作業場所を立てられなければ、一時的な失敗として呼び直す。CI 待ちから再開した run も作成順で順位が付くので、先に動いていた新しい run より前に入ることがあり、そのときは新しい run が終わるか CI 待ちになるまで、ワークスペースの同時実行数を再開した run の数だけ超えて動く(新しい run は止めない。再開した run は CI 待ちの間も Pod を持っているので、Pod は増えない)。リーダーを取った最初の回と 30 秒ごとに、run を拾う前に CI 待ちの run を見回る(`Executor.WatchCI`。CI の結果が出たら再開し、時間の上限を過ぎたら終える)、続けて終わっていないレビューの流れを 1 段ずつ進める(`Executor.WatchFlows`。CI が決まったら次の段階へ、次のエージェントが空いていれば run を立てる。メンションが無くても run が立つのは、人の依頼で始まった流れの続きのここだけ)。WIF の設定が無ければ agent は起動せず、run は待機のまま残る)。リーダーでなくなると run の goroutine も止まる(run は `running` のまま残り、次のリーダーが保存した手から続ける。2 台が同じ run を進めかけても、手とツールの結果の一意で片方が `ErrConflict` になって戻る)。
- PR へのコメントは `github_comment_requests` の表に依頼を書き、worker が非同期で GitHub へ書く(取り込み・手動の紐づけのトランザクションは依頼の行を足すだけで、GitHub を呼ばない)。worker は依頼を取ってから API を呼び、終わりの印は条件つきの更新で付ける(呼んでいる間に同じ PR の依頼が出し直されても取りこぼさない)。失敗は間隔を空けて最大 10 回まで再試行し、404・呼び出しの上限以外の 4xx(権限不足など)はログに残して捨てる。
- GitHub の API は `InTx` の中で呼ばない(外部への待ちでロックを持ち続けないため)。API を呼んで結果を持ってから、トランザクションを開く(インストールの確認・手動の紐づけ・ポーリング)。
- そのため `fn` は何度呼ばれてもよいように書く。外の変数に `append` や加算をせず、代入で結果を返す。
- イベントの送信や S3 への書き込み・削除のような外部への副作用は `fn` の中で直接せず、`app.AfterCommit(ctx, f)` に登録する。コミットに成功した試行の分だけが登録順に呼ばれ、ロールバックした試行・再試行の前の試行の分は捨てられる。トランザクションの外で呼ぶとすぐ実行する。

### Repository と外部境界

- interface は使う側の `app/<ctx>/repository.go` に置く(例: `appworkspace.Repository`、`appteam.Repository`。招待は `workspace` パッケージに属し、`appworkspace.Repository` が扱う)。
- DB の実装は `infra/db`(`NewWorkspaceRepository` 等)。GORM のモデル(`workspaceRow` のような非公開の `xxxRow`)は `infra/db` に閉じ込め、`domain` の型と相互に変換する。`app` / `http` に GORM の型を出さない。
- JWT 検証は `http` の認証ミドルウェアだけが使うため、interface `TokenVerifier` を `http/middleware.go` に、実装 `Verifier` を `infra/auth` に置く。
- 不在は Repository 実装が `gorm.ErrRecordNotFound` を `domain.ErrNotFound` に、一意制約違反を `domain.ErrConflict` に包み直して返す(`error-handling.md`)。

### DI

- 配線は `server/cmd/relaydesk/main.go` の手書きコンストラクタ注入だけで行う(`NewService(...)` に Repository・`db.Tx` を渡す)。DI コンテナやグローバル変数は使わない。
- 現在時刻は `now func() time.Time` のように注入し、テストで固定できるようにする。

## Why

- 関心の分離: ビジネスロジックは domain、手順は app、I/O は infra、HTTP の都合は http に置くと、どこを読めば何が分かるかが一定になる。
- 逆向きの依存を許すと、テストで差し替えられなくなり、層の独立性が崩れる。interface を使う側(app)に置くのはそのため。
- Service にロジックを書くと、ロジックが Service と domain に二重化し、domain がテーブルの写しになる。
- 読み取りに `WorkspaceScope` を要求すると、メンバー確認を通らずに他のワークスペースのデータを読むコードが書けなくなる。

## How to apply

✅ 更新系 Service の形

```go
err := s.tx.InTx(ctx, func(ctx context.Context) error {
    scope, err := s.Scope(ctx, actor, wsID) // メンバーでなければ ErrNotFound
    if err != nil {
        return err
    }
    ws, err := s.repo.FindForUpdate(ctx, scope)
    if err != nil {
        return err
    }
    ws, err = ws.RemoveMember(scope, target) // 権限と不変条件は集約が判定する
    if err != nil {
        return err
    }
    return s.repo.Save(ctx, ws)
})
```

❌ Service で `if role == access.RoleAdmin` のように判定する / `app` から `infra/db` を import する / 「読み取りのスコープ」の例外以外で、ワークスペースのデータを読む Repository のメソッドがワークスペース ID の `uuid` を直接受ける。

## 関連

- rule: [server-domain](server-domain.md) / [error-handling](error-handling.md) / [server-http-api](server-http-api.md)
