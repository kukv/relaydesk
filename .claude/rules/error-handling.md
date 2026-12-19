---
paths:
  - "server/**/*.go"
---

# Error Handling

`server/` のエラー設計と「不在」の表し方。全層に適用する。

## Rule

### 「nil かつエラー無し」を返さない

- 単一値の検索は `(T, error)` を返す。見つからなければ `domain.ErrNotFound` を `%w` で包んだエラーを返す(`fmt.Errorf("%w: workspace", domain.ErrNotFound)`)。
- domain / app の公開 API で「nil の `*T`、エラーも nil」という返し方をしない。有無は値オブジェクトのゼロ値・種類か `(T, bool)` で表す(`server-domain.md`)。
- 一覧は 0 件なら空のスライスを返す。エラーにしない。
- どうしても nil を「不在」の意味で返したい場合は、**事前にユーザに理由を示して承認を得る**。勝手に導入しない。
- 生成コードの API 型(`http/api`)と `infra/db` の `xxxRow` の `*string` 等は、JSON / DB の NULL を写すためのものなので対象外。

### ドメインエラー

`domain/errors.go` の 5 種を `%w` で包んで使う。新しい種類を勝手に増やさない(増やすときはユーザの承認を得る)。

| エラー | 使う場面 |
|---|---|
| `domain.ErrValidation` | 値オブジェクトの検証失敗、リクエストの形式不正、本文で参照する ID(ステータス・ラベルなど)の不在・別のワークスペース・見えないプロジェクト(`unknown <種類>`) |
| `domain.ErrNotFound` | 対象が無い。**ワークスペースのメンバーでない人からの操作も NotFound**(ワークスペースの存在を漏らさない) |
| `domain.ErrForbidden` | メンバーだが役割の権限が足りない |
| `domain.ErrConflict` | 状態と矛盾する操作(最後の管理者の削除、重複した招待、一意制約違反、期限切れの招待の承認) |
| `domain.ErrUnauthenticated` | トークンが無い・不正 |

- `infra` は DB のエラーをドメインエラーに包み直す(`gorm.ErrRecordNotFound` → `ErrNotFound`、`gorm.ErrDuplicatedKey` → `ErrConflict`)。
- 本文で参照する ID(ステータス・ラベルなど)の不在・別のワークスペース・見えないプロジェクトは、`FindShared*` などの参照用の読み取りが `ErrValidation`(`unknown <種類>`)で返す。404 にしない。
- Service はエラーを `return err` で素通しする。catch して別のエラーに詰め替えない。
- 例外: 業務上の分岐に使う場合は `errors.Is` で見てよい(`ErrNotFound` なら新規登録へ進み、それ以外は返す、など)。
- 例外: 既存の GitHub App の登録と鍵の入れ替え(`appgithub` の `rejectedByGitHub`)は、GitHub が要求を受け付けなかった `github.ErrRejected` を `ErrValidation` に包み直す。利用者が設定を直せば通る失敗なので、理由(操作とステータス。秘密と GitHub の本文は入れない)を 400 で見せる。ほかの経路の `ErrRejected` はそのまま。
- データ破損のように 404 にしてはいけないエラーは `%v` で包み、`ErrNotFound` が外に漏れないようにする。

### HTTP への変換

- ドメインエラーから HTTP への変換は `server/internal/http/errors.go` の `WriteError`(`classify`)1 か所だけで行う。handler・Service でステータスを決めない。
- レスポンスは `{ code, message }`(`api.Error`)で統一する。

| エラー | ステータス | `code` |
|---|---|---|
| `domain.ErrValidation` | 400 | `validation`(`message` に理由を出す) |
| `domain.ErrForbidden` | 403 | `forbidden` |
| `domain.ErrNotFound` | 404 | `not_found` |
| `domain.ErrConflict` | 409 | `conflict` |
| `domain.ErrUnauthenticated` | 401 | `unauthorized` |
| それ以外 | 500 | `internal`(`message` は固定。原因はログにだけ出す) |

- 400 以外は `message` を固定文言にし、内部のエラー文を返さない。

## Why

- 「nil かつエラー無し」は呼び出し側が分岐し忘れても型が教えてくれない。エラーで返せば無視できず、不在の理由も残る。
- 非メンバーを 404 にするのは、他人のワークスペースの ID が存在するかどうかを推測させないため。
- 変換を 1 か所に集めると、ステータスと `code` の対応が API 全体で揃い、新しいエラーの扱いもそこを見れば分かる。
- Service で詰め替えると、エラーの種類が層ごとに増えて追えなくなる。

## How to apply

✅ `return workspace.Workspace{}, fmt.Errorf("%w: workspace", domain.ErrNotFound)` / Service は `if err != nil { return err }`
❌ `func FindByID(...) (*Workspace, error)` で `nil, nil` を返す / handler で `c.JSON(404, ...)` を直接書く / Service で `ErrNotFound` を `ErrConflict` に詰め替える。

## 関連

- rule: [server-architecture](server-architecture.md) / [server-domain](server-domain.md) / [server-http-api](server-http-api.md)
