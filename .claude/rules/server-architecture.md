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
infra(db = GORM、auth = JWKS・userinfo)

domain(集約・値オブジェクト・ドメインエラー)← どの層からも参照してよい
config(環境変数の読込)← main と infra が参照する
```

- 依存は `http → app ← infra`。`domain` は `domain` 自身と標準ライブラリ・`github.com/google/uuid` 以外を import しない。server 内のパッケージでは、`app` は `domain` と `app` だけを import する。
- `app` は `infra` / `http` を import しない。`domain` は他のどの層も import しない。

### Service(`app/<ctx>/service.go`)

- 薄い orchestration に留める。Repository で集約を読む → 権限を確かめる(集約の `RequireMember` / `RequireCan` 等)→ 集約のメソッドを呼ぶ → 保存する。
- 判定・計算・状態遷移は集約に置く(`server-domain.md`)。Service に `if` でビジネス判定を書かない。
- 公開メソッドの引数・戻り値は値オブジェクトと集約で表し、生の `string` / `int` を引き回さない(詳細は `server-domain.md`)。区分の判定は区分の型の述語メソッドで書き、Service / handler / infra で区分の定数と `==` 比較しない。
- 第 1 引数は `ctx context.Context`、操作するユーザーは `actor` で受ける。

### 読み取りのスコープ

ワークスペースに属するデータを読む Repository のメソッドは、ワークスペース ID ではなく `access.WorkspaceScope` を受け取る。`WorkspaceScope` を作ってよいのは `app/workspace` の `Service.Scope` だけ(メンバーでなければ `ErrNotFound`)。

### トランザクション

- 更新系のユースケースは Service が `app.TxRunner` の `InTx` でトランザクションを張る。1 リクエスト = 1 ユースケース = 1 トランザクション。
- 実装は `infra/db` の `db.Tx`。トランザクションを ctx に載せ、Repository は `conn(ctx, base)` で拾う。
- ctx にすでにトランザクションが載っていれば `InTx` は新しく開かず外側に参加する(コミット・ロールバックは外側が決める)。
- 同時更新が問題になる行は `FindByIDForUpdate` のようにトランザクション内でロックして読む。

### Repository と外部境界

- interface は使う側の `app/<ctx>/repository.go` に置く(例: `workspace.Repository`、`invitation.Repository`)。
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
    ws, err := s.repo.FindByIDForUpdate(ctx, id)
    if err != nil {
        return err
    }
    ws, err = ws.RemoveMember(actor, target) // 権限と不変条件は集約が判定する
    if err != nil {
        return err
    }
    return s.repo.Save(ctx, ws)
})
```

❌ Service で `if role == workspace.RoleAdmin` のように判定する / `app` から `infra/db` を import する / ワークスペースのデータを読む Repository のメソッドがワークスペース ID の `uuid` を直接受ける。

## 関連

- rule: [server-domain](server-domain.md) / [error-handling](error-handling.md) / [server-http-api](server-http-api.md)
