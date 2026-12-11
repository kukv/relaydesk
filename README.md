# relaydesk
A self-hosted task manager with workspaces, projects, milestones and AI agents that pick up tasks and open pull requests

## ローカルでの起動

必要なもの: [mise](https://mise.jdx.dev/)、Docker。

```bash
mise install        # Go と gotestsum を入れる
mise run up         # Postgres・Zitadel・NATS・Garage を起動し、.env.idp(AUTH_*)の生成と添付のバケットの用意をする
mise run server     # API サーバを起動する(:8090)
mise run worker     # ワーカーを起動する
mise run down       # 依存を止める
```

動作の確認:

```bash
curl -fsS localhost:8090/healthz                                 # ok
curl -s -o /dev/null -w '%{http_code}\n' localhost:8090/api/me   # 401(トークンなし)
```

そのほかのタスクは `mise tasks` で一覧できる(`gen` / `test` / `lint`)。

## コンテナイメージ

`v*` のタグを push すると `ghcr.io/kukv/relaydesk:<version>` が公開される。モードは引数で渡す。

```bash
docker build -t relaydesk:dev .
# 環境変数が要る(下の表)。AUTH_* は .env.idp、DATABASE_URL と EVENT_BUS_URL は localhost の例
docker run --rm --env-file .env.idp \
  -e DATABASE_URL='postgres://relaydesk:relaydesk@localhost:5432/relaydesk?sslmode=disable' \
  -e EVENT_BUS_URL='nats://localhost:4222' \
  relaydesk:dev server   # または worker。引数なしは使い方を出して終了コード 2
```

## リバースプロキシ

画面はワークスペースの変更を SSE(`GET /api/workspaces/{workspaceId}/events`)で受ける。前にリバースプロキシを置くときは:

- この経路のレスポンスをバッファリングしない(server は `X-Accel-Buffering: no` を返すので、nginx はそれに従う。ほかのプロキシは設定で止める)
- 読み取りのタイムアウトを 25 秒より長くする(server は 25 秒ごとにコメント行を送り、接続は最長 15 分で server から閉じる)

## 環境変数

| 名前 | 必須 | 既定値 / 例 |
| --- | --- | --- |
| `PORT` | いいえ | `8090` |
| `DATABASE_URL` | いいえ | `postgres://relaydesk:relaydesk@localhost:5432/relaydesk?sslmode=disable` |
| `EVENT_BUS_URL` | いいえ | `nats://localhost:4222`(複数台の間でイベントを運ぶ NATS。server だけが使う) |
| `STORAGE_ENDPOINT` | いいえ | `http://localhost:3900`(添付を置く S3 互換のオブジェクトストレージ。server が読み書きに使う) |
| `STORAGE_PUBLIC_ENDPOINT` | いいえ | 未設定なら `STORAGE_ENDPOINT`(ダウンロード用の presigned URL に入れる、ブラウザから届く接続先) |
| `STORAGE_REGION` | いいえ | `garage` |
| `STORAGE_BUCKET` | いいえ | `relaydesk-attachments` |
| `STORAGE_ACCESS_KEY` | いいえ | ローカルの Garage の開発用の固定キー(本番は必ず設定する) |
| `STORAGE_SECRET_KEY` | いいえ | ローカルの Garage の開発用の固定キー(本番は必ず設定する) |
| `AUTH_ISSUER` | はい | `http://localhost:8081` |
| `AUTH_AUDIENCE` | はい | API の audience(`mise run up` が生成) |
| `AUTH_JWKS_URL` | はい | `http://localhost:8081/oauth/v2/keys` |
| `AUTH_USERINFO_URL` | はい | `http://localhost:8081/oidc/v1/userinfo` |
| `AUTH_CLIENT_ID` | はい | SPA のクライアント ID(`mise run up` が生成) |
| `AUTH_REDIRECT_URI` | はい | `http://localhost:8080/auth/callback` |
| `AUTH_POST_LOGOUT_REDIRECT_URI` | いいえ | `http://localhost:8080/` |
| `AUTH_EXTRA_SCOPES` | いいえ | IdP 固有のスコープ(空白区切り) |
| `BOOTSTRAP_ADMIN_SUBJECTS` | いいえ | 最初のシステム管理者にする subject(カンマ区切り)。管理者が 1 人もいないときだけ使う |

`AUTH_*` は `mise run up` が repo ルートの `.env.idp` に書き出し、mise が読み込む。
