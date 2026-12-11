---
paths:
  - "server/internal/domain/**/*.go"
---

# Server Domain

`server/internal/domain` はリッチドメインモデル指向。テーブル定義の写し(貧血モデル)にしない。集約は object graph を持ち、ビジネスロジックは集約・値オブジェクトのメソッドとして書く。

## Rule

### リッチドメイン

- ビジネスロジックは domain に置く: 役割と権限(`WorkspaceRole.Can` と、集約の非公開メソッド `require`。ロール → 操作ごとの権限の対応表で判定し、ロール名で分岐しない)、招待の有効性(`Invitation.Accept` / `Decline` が確認済みメールアドレス・状態・期限を判定する)、最後の管理者を失う操作の拒否(`Workspace.RemoveMember` / `ChangeRole`)。
- 集約に「なぜ存在するか / 何ができるか」を言えるメソッドが無いなら貧血。メソッドを持たせるか概念ごと削る。
- 集約は object graph。子を ID で持たず子そのものを持つ(`workspace.Workspace` は `[]Member` を持つ)。別の集約を指すときだけ ID(`Team.WorkspaceID`)。
- 作成日時などの永続化メタは集約に持たせない(`infra/db` の `xxxRow` の `CreatedAt` 等に留める)。
- 外部ライブラリは標準ライブラリと `github.com/google/uuid` だけ。それ以外が要りそうならユーザに確認する。

### 値オブジェクト

- ID・名前・メールアドレスなどは型付きの値にする。集約の ID は `type ID uuid.UUID`(`NewID` で UUIDv7、`ParseID` で検証付き変換)。数量・名前などは非公開フィールド 1 つの struct(`type Name struct{ v string }`)にし、`NewXxx(raw) (Xxx, error)` で生成時に検証する。検証失敗は `domain.ErrValidation` を `%w` で包む。
- 生の値は `String()` のような取り出しメソッドで返す。フィールドを公開しない。
- **domain / app の公開メソッドの引数・戻り値は値オブジェクトと集約で表し、生の `string` / `int` を引き回さない**。例外は判定結果の `bool`(`IsAdmin()` 等。VO で包まない)、時刻の `time.Time`、`context.Context`、domain 内の計算途中・集計の数値。
- 一覧は型付き要素のスライス・map で返してよい(`[]workspace.Member`)。要素とキーは VO・集約にし、`[]string` や `map[string]int` にしない。集合自体に振る舞いがある場合だけ専用の型にする。
- 「有無」を持つ値はゼロ値と種類を持つ値オブジェクトか、`(T, bool)` の comma-ok で表す。`*T` で有無を表さない。

### 区分(enum 相当)

- 区分は `type Role string` と定数で定義し、`ParseXxx` で DB 等からの文字列を検証して戻す。
- **区分の判定は区分の型の述語メソッドで表し、外側で `==` 比較しない**。`m.Role == workspace.RoleAdmin` と書かず `m.Role.IsAdmin()` と書く。判定の所在を区分に集めると、区分を増やしたときの影響が区分の中に閉じる。
- **区分の意味を表す述語は、呼び出し元が無くても消さない**。参照ゼロでもデッドコード扱いしない。
- 述語が足りなければ、外側で比較する前に区分の型に足す。

### 不変更新と生成

- 新しい集約は名前の付いたコンストラクタ関数で作る(`workspace.Create`、`team.Create`。招待は `Workspace.Invite` が発行する)。採番(`NewID`)のように、引数だけでは作れない生成を担う。
- 更新メソッドは値レシーバで受け、コピーを書き換えて新しい値を返す(`func (w Workspace) Rename(n Name) Workspace`)。呼び出し元の値は変えない。
- スライスを持つ集約はコピーを書き換える前に `slices.Clone` する。元の値とスライスの中身を共有したまま書き換えない。
- 不変条件に反する操作は `(T, error)` でエラーを返す(最後の管理者の降格は `domain.ErrConflict`、権限不足は `domain.ErrForbidden`)。

### パッケージ

- 概念ごとにパッケージを分ける(`workspace`(招待を含む)/ `team` / `access` / `principal` / `user`)。ドメインエラーは `domain/errors.go` に集める。
- メンバーは 1 段目から「人 / エージェント」を区別できる形で持つ。

## Why

- 貧血モデルにすると判定が Service や handler に流れ出し、同じ規則が何か所にも書かれる。
- 値オブジェクトを公開 API に通すと、検証済みの値しか流れず、引数の取り違え(ワークスペース ID とチーム ID 等)が型で防げる。
- `==` 比較を外に散らすと、区分を増やしたときにすべての比較箇所を探すことになる。述語はその区分が表すべき意味そのものなので、今呼ばれていなくても残す。
- コピーを書き換えて返せば呼び出し元の値は壊れない。スライスは Go の値コピーでも中身を共有するので、Clone しないと元の集約まで書き換わる。

## How to apply

✅ `if !m.Role.Can(access.PermMemberManage) { ... }` / `if m.Role.IsAdmin() { ... }` / `w.Members = append(slices.Clone(w.Members), m)`
❌ `if m.Role == workspace.RoleAdmin` / 公開メソッドが `name string` を受ける / `w.Members[i].Role = role` を Clone せずに行う / 集約が `TeamID` だけを持ち、チームの中身を Service で引き直して判定する。

## 関連

- rule: [server-architecture](server-architecture.md) / [error-handling](error-handling.md) / [testing](testing.md)
