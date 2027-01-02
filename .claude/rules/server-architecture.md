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

- ワークスペースに属するデータを読む Repository のメソッドは、ワークスペース ID ではなく `access.WorkspaceScope` を受け取る。プロジェクトの中のデータを読み書きするメソッドは `access.ProjectScope` を受け取り、そのプロジェクトの行だけを対象にする。
- スコープを作ってよい場所は決まっている。メンバーでない・プロジェクトが無い・見られないは、区別せず `ErrNotFound` にする。
  - `WorkspaceScope`: `appworkspace.Service.Scope`(人)と `AgentScope`(エージェント)だけ。
  - `ProjectScope`: `appproject.Service` の `ProjectScope`・`LockedProjectScope`(人)と `AgentProjectScope`・`LockedAgentProjectScope`(エージェント)だけ。
  - 主体の無いスコープ(`access.GrantAutomation`): `appproject.Service.AutomationScope` だけ。worker のルールと GitHub の配信の取り込みだけが使う。
- プロジェクトをまたいで読むメソッドは `infra/db/visibility.go` の `visibleProjectIDs` で「見られるプロジェクト」に絞る。可視性の SQL はこの 1 か所だけに書き、domain の `Project.RoleFor` と同じ条件に保つ(`TestProjectAPI_VisibilityConsistent` がずれを検査する)。
- エージェントの読み書きは、いつもエージェント自身のスコープで可視性と権限を確かめる(`AutomationScope` を使わない)。エージェントもルールも、書き込みは人の変更と同じ経路(履歴・通知・送信箱・SSE の合図)を通す。
- ルールが起こした変更では出来事を送信箱に書かない。ルールの変更でルールが動き、変更が連鎖するのを防ぐため。
- worker の自動修正の処理は `AutomationScope` を使わず、ワークスペースの自動化のサービスアカウントを行為者にして人と同じ経路で書く(プロジェクトから外せば書けなくなる)。自動化は自動修正の設定とフックでだけ参加者が変わる(`project.RequireManualChange`)。手で作ったサービスアカウントは人の手で参加者にできる。どちらもチーム・担当者・オーナーにはできない(`team.RequireManualMember`・`project.RequireHumanOwner`)。

#### 例外(生の ID を受ける・可視性で絞らない)

主体を持たずスコープを作れない処理(worker・agent・Webhook の受け口)、スコープを作るための読み取り、権限を確かめた同じトランザクションの中で動くフックは、生のワークスペース ID などを受けてよい。例外にするときは次を守る。

- 呼び出し元を限り、**誰が・どのトランザクションの中で呼ぶかと理由を、そのメソッドの doc コメントに書く**。このファイルには足さない。
- 読んだ値(封じた秘密を含む)を利用者に返さない。返すなら、呼び出し元が権限を確かめた後に限る。
- 見られないものを返す可視性の例外は、存在や件数だけを漏らす形にする(キー・タイトルなどの中身はゼロ値にする)。

### ロック順

- デッドロックを避けるため、複数の行を押さえるときは次の全体の順に取る: ワークスペース(ふつうは `FOR SHARE`。ほかの書き込みと直列にする操作だけ、最初から `FOR UPDATE`)→ チーム → カタログ(ステータス → ラベル → プロパティ定義 → マイルストーン)→ プロジェクト → タスク → コメント → エージェントの run → レビューの流れ。同じ種類の行を複数押さえるときは ID 昇順。
- 招待の承認だけは、招待(`FOR UPDATE`)→ ワークスペース(`FOR UPDATE`)の順。招待の操作にワークスペースのロックを足すときもこの順にする。
- 連番を取る操作(タスクの作成・移動)は、タスクの行より先にプロジェクトの行を `FOR UPDATE` で取る。
- 順を外れる箇所(まれな 40P01)は、一番外側の `InTx` の再試行で吸収する。外すときは理由をコードのコメントに書く。
- 子の集合(参加者・担当者・ラベル・関連)は差分で保存する(無くなった行を消し、増えた行を足す)。丸ごと消して入れ直すと、並行するフックが消した行を書き戻してしまう。

### トランザクション

- 更新系のユースケースは Service が `app.TxRunner` の `InTx` でトランザクションを張る。1 リクエスト = 1 ユースケース = 1 トランザクション。
- 実装は `infra/db` の `db.Tx`。トランザクションを ctx に載せ、Repository は `conn(ctx, base)` で拾う。
- ctx にすでにトランザクションが載っていれば `InTx` は新しく開かず外側に参加する(コミット・ロールバックは外側が決める)。
- 同時更新が問題になる行は `FindForUpdate(scope)` のようにトランザクション内でロックして読む。
- 一番外側の `InTx` は、デッドロック(40P01)と直列化の失敗(40001)のときに、合わせて 3 回まで `fn` を呼び直す。入れ子の `InTx` と、ctx が取り消された後は再試行しない。
- そのため `fn` は何度呼ばれてもよいように書く。外の変数に `append` や加算をせず、代入で結果を返す。
- イベントの送信や S3 への書き込み・削除のような外部への副作用は `fn` の中で直接せず、`app.AfterCommit(ctx, f)` に登録する。コミットに成功した試行の分だけが登録順に呼ばれる。トランザクションの外で呼ぶとすぐ実行する。
- GitHub の API と LLM は `InTx` の中で呼ばない(外部への待ちでロックを持ち続けないため)。呼んで結果を持ってから、トランザクションを開く。
- worker と agent は、advisory lock のリーダー(`infra/db/lock.go`)で処理を 1 台に絞る。`work` に渡す ctx はロックを持っている間だけ生きる。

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
