# relaydesk
A self-hosted task manager with workspaces, projects, milestones and AI agents that pick up tasks and open pull requests

## ローカルでの起動

必要なもの: [mise](https://mise.jdx.dev/)、Docker。

```bash
mise install        # Go と gotestsum を入れる
mise run up         # Postgres・Zitadel・NATS・Garage を起動し、.env.idp(AUTH_*)の生成と添付のバケットの用意をする
mise run server     # API サーバを起動する(:8090)
mise run worker     # ワーカーを起動する(ルールを動かすのに要る)
mise run down       # 依存を止める
```

動作の確認:

```bash
curl -fsS localhost:8090/healthz                                 # ok
curl -s -o /dev/null -w '%{http_code}\n' localhost:8090/api/me   # 401(トークンなし)
```

そのほかのタスクは `mise tasks` で一覧できる(`gen` / `test` / `lint`)。

### ルールとワーカー

ローカルの NATS は JetStream を有効にして起動する(`compose.yml` の `-js`)。ルールは server ではなく worker が動かすので、`mise run worker` を動かしていないとルールは実行されない(変更は送信箱に溜まり、worker を起動すると処理される)。worker も server と同じ `EVENT_BUS_URL` を使い、JetStream のある NATS に繋がらないと起動しない。

worker は次のことをする。

- 送信箱に溜まった出来事を JetStream へ送る
- 出来事を受けて、有効なルールを実行する
- 既定のルールが無いワークスペースに、既定のルールを入れる(起動時)
- 古い実行の記録と、処理済みの印を消す

### 画面(web)

```bash
cd web && npm install   # 初回だけ
mise run web            # dev server を起動する(http://localhost:8080。/api と /config.json は :8090 へ proxy)
```

`mise run up` と `mise run server` を動かしたまま http://localhost:8080 を開き、「サインイン」から Zitadel の `admin@localhost` / `Password1!`(`mise run up` が作るローカル用の利用者)で入る。dev server は `127.0.0.1` で待ち受ける。

### 最初のシステム管理者

`admin@localhost` は最初はシステム管理者でない(ワークスペースを作れない)。IdP の subject(Zitadel ではユーザー ID)を `BOOTSTRAP_ADMIN_SUBJECTS` に渡してサーバを起動し直す。システム管理者が 1 人もいないときだけ、その利用者がサインインした時点でシステム管理者になる。

1. ユーザー ID を調べる。Zitadel のコンソール(http://localhost:8081/ui/console)に `admin@localhost` で入り、「Users」で利用者を開くと ID が出る
2. サーバを起動し直す

   ```bash
   BOOTSTRAP_ADMIN_SUBJECTS=<ユーザー ID> mise run server
   ```

3. 画面を開き直す(サインインし直してもよい)。アカウントのメニューに「システム管理」が出る

### 2 人目の利用者(任意)

招待やメンションを試すときは、Zitadel のコンソールの「Users」→「New」で利用者を足す(例: `member@localhost`。メールアドレスは確認済みにする)。システム管理者がワークスペースの設定の「メンバー」からそのメールアドレスを招待し、2 人目でサインインして招待を承認する。サインアウトすると Zitadel のセッションも終わるので、同じブラウザで別の利用者に切り替えられる。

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

GitHub 連携の入る前の版から上げるときは、古い版と新しい版の worker・server を同時に動かさない(Kubernetes なら `strategy: Recreate` にするか、先に古いものを 0 台にしてから新しいものを起動する)。新しい worker は起動時に、既存のワークスペースへ GitHub 連携の既定のルールを足す。古い版はそのルールを読めない。

## リバースプロキシ

画面はワークスペースの変更を SSE(`GET /api/workspaces/{workspaceId}/events`)で受ける。前にリバースプロキシを置くときは:

- この経路のレスポンスをバッファリングしない(server は `X-Accel-Buffering: no` を返すので、nginx はそれに従う。ほかのプロキシは設定で止める)
- 読み取りのタイムアウトを 25 秒より長くする(server は 25 秒ごとにコメント行を送り、接続は最長 15 分で server から閉じる)

## GitHub 連携

プルリクエストをタスクに紐づけ、ルール(PR の作成・マージ・クローズ・レビュー)を動かせる。GitHub App を登録し、環境変数を渡すと有効になる。

### GitHub App の登録

GitHub の Settings → Developer settings → GitHub Apps で新しい App を作る。

- Webhook URL: `https://<host>/webhooks/github`。Webhook secret は `GITHUB_WEBHOOK_SECRET` と同じ値にする
- Callback URL: `https://<host>/github/callback`
- 「Request user authorization (OAuth) during installation」を有効にする
- Setup URL は使わない
- Repository permissions(すべて Read-only): Pull requests・Checks・Commit statuses・Metadata
- Subscribe to events: `pull_request`・`pull_request_review`・`check_suite`・`status`・`installation`・`installation_repositories`

作った App の ID・スラッグ(URL の `apps/<slug>`)・Client ID・Client secret・秘密鍵(Private key を生成してダウンロードする)を、次の環境変数で渡す。ワークスペースの設定の「GitHub 連携」から、管理者がインストールをつなぐ。

| 名前 | 必須 | 例 |
| --- | --- | --- |
| `GITHUB_APP_ID` | 6 つすべてか、すべて無し | `123456` |
| `GITHUB_APP_SLUG` | 同上 | `your-app` |
| `GITHUB_APP_CLIENT_ID` | 同上 | App の Client ID |
| `GITHUB_APP_CLIENT_SECRET` | 同上 | App の Client secret |
| `GITHUB_APP_PRIVATE_KEY` | 同上 | PEM の本文(`-----BEGIN ... KEY-----` から末尾まで) |
| `GITHUB_WEBHOOK_SECRET` | 同上 | Webhook secret と同じ値 |
| `GITHUB_API_URL` | いいえ | `https://api.github.com` |
| `GITHUB_WEB_URL` | いいえ | `https://github.com` |

- 6 つがすべて無ければ GitHub 連携は無効(`/webhooks/github` は 404 で、画面にも出ない)。一部だけ設定すると、足りない名前を出して起動に失敗する
- `GITHUB_APP_PRIVATE_KEY` は実際の改行を含む PEM のテキストで渡す。`\n` と書いた(エスケープした)改行は受け付けない
- `GITHUB_API_URL`・`GITHUB_WEB_URL` は GitHub Enterprise やテストで接続先を差し替えるときだけ設定する

`/webhooks/github` だけを公開するときは、プロキシでリクエスト本文の大きさを制限する。署名を確かめる前に、アプリは最大 25 MiB(GitHub の配信の上限)の本文を受け取る。

受信した配信は DB に書いてから処理する(worker が取り込む)。処理済み・失敗の配信は 7 日、CI の結果は 30 日で、worker が消す。管理者がインストールをつなぎ始めたときの記録(GitHub の画面へ進む前に作る、期限つきの記録。つないだインストールそのものではない)も、期限が過ぎたら worker が消す。取りこぼした配信は、worker が 5 分ごとのポーリングで補う。

## 環境変数

| 名前 | 必須 | 既定値 / 例 |
| --- | --- | --- |
| `PORT` | いいえ | `8090` |
| `DATABASE_URL` | いいえ | `postgres://relaydesk:relaydesk@localhost:5432/relaydesk?sslmode=disable` |
| `EVENT_BUS_URL` | いいえ | `nats://localhost:4222`(イベントを運ぶ NATS。server と worker が使う。worker には JetStream が要る) |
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
