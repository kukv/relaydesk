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

プルリクエストをタスクに紐づけ、ルール(PR の作成・マージ・クローズ・レビュー)を動かせる。GitHub App はワークスペースごとに 1 つ持ち、管理者が設定の画面から作る。環境変数で渡すのは `PUBLIC_URL` と `SECRET_ENCRYPTION_KEY` の 2 つで、下の 2 つは接続先の差し替え用。

| 名前 | 必須 | 例 |
| --- | --- | --- |
| `PUBLIC_URL` | GitHub 連携または MCP を使うなら `SECRET_ENCRYPTION_KEY` と一緒に | `https://relaydesk.example.com`(relaydesk の公開 URL。末尾の `/` は除く) |
| `SECRET_ENCRYPTION_KEY` | GitHub 連携またはエージェントを使うなら | 32 バイトを標準の base64 にした値(例: `openssl rand -base64 32`) |
| `GITHUB_API_URL` | いいえ | `https://api.github.com` |
| `GITHUB_WEB_URL` | いいえ | `https://github.com` |

- server と worker の両方に `PUBLIC_URL` と `SECRET_ENCRYPTION_KEY` を渡す。`SECRET_ENCRYPTION_KEY` は server と worker で同じ値にする。違うと、server が保存した秘密を worker が開けず、配信の取り込みとポーリングが失敗する
- `PUBLIC_URL` と `SECRET_ENCRYPTION_KEY` がどちらも無ければ GitHub 連携は無効(`/webhooks/github/` の下は 404 で、画面にも出ない)。GitHub 連携には両方が要る。`PUBLIC_URL` だけがある、または鍵が 32 バイトでなければ、起動に失敗する。`SECRET_ENCRYPTION_KEY` だけがある場合は、GitHub 連携は無効のままエージェントが有効になる(下の「エージェント」)
- `SECRET_ENCRYPTION_KEY` は、App の Client secret・秘密鍵・Webhook secret を DB に置くときの暗号化に使う。この鍵はエージェントの API キーの暗号化にも使う。この鍵を失うと保存した秘密を開けないので、ワークスペースの App を作り直し、エージェントの API キーを入れ直す
- `GITHUB_API_URL`・`GITHUB_WEB_URL` は GitHub Enterprise やテストで接続先を差し替えるときだけ設定する
- 以前の `GITHUB_APP_*` と `GITHUB_WEBHOOK_SECRET` は使わない(渡しても読まない)

### App の作成とインストール

ワークスペースの管理者が、設定 → GitHub 連携で「組織 / 個人」・組織名・App の名前を入れて「GitHub で作成」を押す。relaydesk が GitHub App Manifest を GitHub へ送り、GitHub の画面で承認すると relaydesk に戻って App が登録される。

- App は private(作ったアカウントの組織・個人だけが入れられる)。権限(Pull requests は Read and write、Checks・Commit statuses・Metadata は Read-only)と購読するイベント(`pull_request`・`pull_request_review`・`check_suite`・`status`)、Webhook の URL は relaydesk が埋めるので、GitHub の画面で設定しなくてよい
- 1 つのワークスペースに App は 1 つ。すでにあるときは作れない。「登録を消す」で relaydesk の登録を消せる(GitHub 側の App は残るので、GitHub の設定から消す)
- PR へコメントを書くため、Pull requests の権限は書き込み。以前に作った App は、GitHub の App の設定で Pull requests を Read and write に上げ、組織のインストールの更新を承認する。新しい版を動かす前に済ませる(権限が無いと、コメントの書き込みは失敗してログに残るだけで、取り込みとルールは止まらない)
- 作った App は、同じ画面の「組織に入れる」から GitHub のインストールの画面へ進んで入れる。App を作ったアカウントのインストールだけが記録される

### 紐づけの種類と PR へのコメント

PR とタスクの紐づけには種類がある。PR のタイトル・本文・ブランチ名にあるタスクのキーから、relaydesk が紐づける。

- 閉じる(`closes`、既定): キーだけを書いたとき。ブランチ名のキーと手動の紐づけも閉じる。ルール(PR の作成・マージ・クローズ・レビュー)が動き、「紐づく PR がすべてマージ済み」にも数える
- 参照(`refs`): `Refs`・`References`・`Related to`・`Relates to`・`Part of`(大文字小文字を区別しない。後ろに `:` を付けてもよい)の後ろ(間に空白・改行があってもよい)の最初のキー。そのキーの後ろは、同じ行で空白・タブ・`,`・`、` で区切って続くキーも参照で、改行で終わる。キーは `` `KEY` `` や `[KEY](…)` のように囲んで書いてもよい。同じタスクに閉じるの書き方もあれば閉じるになる。参照の紐づけはルールを動かさず、「すべてマージ済み」にも数えない。タスクの画面には「参照」のバッジが出る

PR が開いている間(下書きを含む)に Webhook の配信または手動で紐づけが足されると、relaydesk は PR に 1 件のコメントを書く。紐づいたタスクのキーとリンク(`<PUBLIC_URL>/w/<ワークスペース>/tasks/<キー>`。タイトルは載せない)を並べる。コメントができた後は、紐づけや種類が変わるたびに同じコメントを更新する。ポーリングだけではコメントを作らない。書き込みは worker が非同期で行い、失敗は最大 10 回まで間を空けて再試行する。404・呼び出しの上限以外の 4xx(権限不足など)はログに残して捨てる。取り込みとルールは、コメントの書き込みを待たない。

### Webhook とプロキシ

Webhook の URL は `https://<host>/webhooks/github/<登録 ID>` で、App を作るときに relaydesk が GitHub へ渡す。登録 ID が違う・署名が合わない配信は、どちらも 401 になる。

Cloudflare Access などで画面を守るときは、`/webhooks/github/` の下を Bypass にして、GitHub から届くようにする。`/webhooks/github/` だけを公開するときは、プロキシでもリクエスト本文の大きさを制限するとよい。アプリは、経路の App の登録と署名のヘッダーの形を確かめてから、最大 5 MiB の本文を 30 秒の期限で読む。

受信した配信は DB に書いてから処理する(worker が取り込む)。処理済み・失敗の配信は 7 日、CI の結果は 30 日で、worker が消す。App の作成の途中の記録(GitHub の画面へ進む前に作る、1 時間で失効する記録)も、期限が過ぎたら worker が消す。取りこぼした配信は、worker が 5 分ごとのポーリングで補う。

## エージェント

AI エージェントをワークスペースのメンバーとして登録できる。エージェントは、メンションされたタスクについて読み・コメントし・タイトル、本文、ステータス、担当者を直せる。コードの変更・PR の作成は今後の段階で入る。

`SECRET_ENCRYPTION_KEY` を渡すと有効になる(`PUBLIC_URL` は要らない)。無ければ、設定の「エージェント」に有効でない旨が出て、作成・変更・削除はできない。鍵の作り方と、server と worker で同じ値にすることは「GitHub 連携」の表のとおり。

- ワークスペースの管理者が、設定 → エージェントで作成・変更・削除する。項目は名前(メンションに使う。英小文字・数字・`-` の 32 文字まで。ワークスペース内で一意)、表示名、モデル、指示文(役割の説明。2 万文字まで)、API キー
- モデルは `claude-opus-5-5`(既定)・`claude-sonnet-5-5`・`claude-haiku-5-5`・`claude-fable-5-2` から選ぶ
- API キーは `SECRET_ENCRYPTION_KEY` で暗号化(AES-256-GCM。エージェントの ID を認証付き関連データに入れる)して DB に置く。平文では保存せず、API はキーを返さない(設定済みかどうかだけを返す)。変更するときにキーの欄を空のままにすれば、今のキーを使い続ける(API では `apiKey` を省く)。キーを空の値にはできない
- `SECRET_ENCRYPTION_KEY` を失うと、登録したエージェントの API キーを開けない。キーを入れ直す(GitHub 連携を使っているときは App も作り直す)
- エージェントを作った後で `SECRET_ENCRYPTION_KEY` を外すと、エージェントは設定の一覧から消えるが、ワークスペースのメンバー(担当者などの候補)には残る。鍵を戻して、そのエージェントを消すまで残る
- エージェントは役割 `member` のワークスペースのメンバーになる。非公開プロジェクトには、直接の参加者として足すと見える(チームには入らない)。エージェントを消すと、メンバーの登録とプロジェクトの参加も消える。担当者や履歴に残った ID はそのまま残る
- 人のメンバーの API(`/members/{principalId}`)では、エージェントの役割を変えたり外したりできない(エージェントは設定の「エージェント」から変える・消す)

### メンションしたときの動き

エージェントが動く(run が立つ)のは、タスクのプロジェクトを見られるエージェントを新しくメンションしたときだけ。

- 対象は、コメントの作成、タスクの作成、タスクの本文の編集(編集では、新しく足したメンションだけ)
- コメントの編集・タスクの複製・ルール・エージェント自身が書いた文のメンションでは動かない
- 非公開プロジェクトのタスクでは、エージェントが直接の参加者であるときだけ動く
- 同じタスクでそのエージェントの run が動いている(待機・実行中)ときにメンションすると、新しい run は立てず、動いている run への追加の依頼になる

run が始まると、エージェントが担当者に加わり、ステータスは未着手(backlog・not_started)のときだけ進行中の既定のステータスになる。進行中より先のタスクは戻さない。

- 3-A2 でエージェントが使える道具は、タスクを読む、コメントする、タイトル・本文・ステータス・担当者を変える、まで。コードの変更はまだできない
- 完了するとタスクに要約のコメントを書く。失敗(トークン・時間の上限、API キーの問題、モデルの応答の問題、依頼した人がタスクを編集できなくなったなど)のときは理由をコメントする
- 中止(タスクを編集できる人が止めた、エージェントが消された、エージェントがタスクを見られない・編集できなくなった)のときはコメントしない
- run のトークンの上限は、設定 → エージェントのページでワークスペースごとに決める(既定 2,000,000、100,000〜100,000,000。キャッシュの読み取りは 1/10 に数える)。時間の上限は 2 時間
- 中止は、タスクのタイムラインの run のカードから、タスクを編集できる人が行う
- worker が同時に動かす run は 4 つまで。run の変化は SSE の `agent_run.changed` で画面へ届く

デプロイ側の要件がふたつある。

- worker から `api.anthropic.com` へ外向きに通信できること
- worker に `SECRET_ENCRYPTION_KEY` を渡すこと。無いと run のループが始まらず、run は待機のまま残る

### 作業するリポジトリ

プロジェクトの持ち主が、プロジェクトの設定で「作業するリポジトリ」を登録する。エージェントが将来作業する先で、GitHub 連携でワークスペースの GitHub App を作り、組織に入れておく必要がある。

- 候補は、ワークスペースの GitHub App のインストールから見えるリポジトリ。App が無い・GitHub 連携が無効なときは登録できない
- 登録するときに説明(前後の空白を除いて 1〜200 文字)を書く。サンドボックスのイメージ(例: `ghcr.io/your-org/sandbox:latest`)は任意で、空なら既定を使う
- GitHub 側でリポジトリが消えても、登録は残る

## MCP

ローカルの AI エージェント(Claude Code・Codex など)が、利用者本人として relaydesk のタスクを読み書きできる。relaydesk が MCP サーバ(`<PUBLIC_URL>/mcp`、Streamable HTTP)と、そのための OAuth 認可サーバ(動的クライアント登録・PKCE S256)を持つ。認可の戻り先はローカルの loopback だけ。

- 有効になる条件は `PUBLIC_URL` があること(「GitHub 連携」の表のとおり `SECRET_ENCRYPTION_KEY` も要る)。無ければ `/mcp`・`/oauth/*`・`/.well-known/oauth-*` は 404
- すでに `PUBLIC_URL` を設定している環境は、このバージョンに上げると自動で `/mcp`・`/oauth/*`・`/.well-known/oauth-*` が公開される
- 開発時は web(:8080)が `/oauth`・`/.well-known`・`/mcp` も server(:8090)へ proxy する
- アクセストークンは 1 時間、リフレッシュトークンは 90 日。リフレッシュトークンは使うたびに入れ替わる

### 接続する

**Claude Code**

```sh
claude mcp add --transport http relaydesk <PUBLIC_URL>/mcp
```

追加したら Claude Code の中で `/mcp` を開き、relaydesk を選んで認証する。ブラウザが開くので、relaydesk にログインして承認画面(`/oauth/consent`)で「許可する」を押す。

**Codex**

`~/.codex/config.toml` に書く。

```toml
[mcp_servers.relaydesk]
url = "<PUBLIC_URL>/mcp"
```

そのうえでログインする。

```sh
codex mcp login relaydesk
```

書き方とコマンドは各ツールのバージョンで変わりうる。詳しくは各ツールの公式ドキュメントを見る。

### 動くことを確かめる

1. 上の手順で接続し、承認する
2. Claude Code に「relaydesk の自分のタスクを一覧して」と頼む。`list_workspaces` で自分のワークスペースの ID を引いたあと `list_my_tasks` が呼ばれ、自分が担当しているタスクが返れば成功
3. アカウントのメニューの「接続中のアプリ」(`/connections`)に、いま接続したアプリが出ていることを確かめる

### 道具

結果は、自分が見られるプロジェクトのものだけ。`workspaceId` は `list_workspaces` で得た ID を使う。

| 道具 | 内容 | 主な入力 |
| --- | --- | --- |
| `list_workspaces` | 参加しているワークスペースの一覧 | なし |
| `list_projects` | ワークスペースの中で見られるプロジェクトの一覧 | `workspaceId` |
| `list_my_tasks` | 自分が担当しているタスクの一覧(コメントや関連は含まない) | `workspaceId` |
| `search_tasks` | タイトル・本文・コメントをキーワードで検索 | `workspaceId`、`query` |
| `get_task` | キー(例: `ABC-123`)でタスクを読む。本文・コメント・関連・紐づいたプルリクエストを返す | `workspaceId`、`key` |
| `get_project_context` | プロジェクトの AI 向けコンテキスト(Markdown) | `workspaceId`、`projectId` |
| `get_workspace_catalog` | ステータス・ラベル・メンバー(人とエージェント)の一覧 | `workspaceId` |
| `create_task` | プロジェクトにタスクを作る | `workspaceId`、`projectId`、`title`(任意: `body`・`statusId`・`assignees`・`dueDate`・`labelIds`) |
| `update_task` | タイトル・本文・ステータス・担当者・期限・ラベルを変える。省略した項目は変えない | `workspaceId`、`key`(任意: 変える項目) |
| `add_comment` | 自分としてコメントを書く | `workspaceId`、`key`、`body` |

- `projectId`・`statusId`・ラベルや担当者の ID は、`list_projects` と `get_workspace_catalog` で得る。プロジェクトのキーではなく ID を使う
- `update_task` の `assignees`・`labelIds` は指定すると丸ごと置き換える。空の配列で全部外す。`dueDate`(`YYYY-MM-DD`)は空文字で外す

### 切断と無効化

- 利用者本人は、アカウントのメニューの「接続中のアプリ」(`/connections`)で、アプリごとに切断できる。切断するとそのアプリのトークンは使えなくなる
- システム管理者が利用者を無効にすると、その利用者は全 API が 403 になり、MCP の接続もすべて切れる。すでに開いている通知の接続(SSE)は、長くても 15 分で切れる

## 環境変数

| 名前 | 必須 | 既定値 / 例 |
| --- | --- | --- |
| `PORT` | いいえ | `8090` |
| `DATABASE_URL` | いいえ | `postgres://relaydesk:relaydesk@localhost:5432/relaydesk?sslmode=disable` |
| `EVENT_BUS_URL` | いいえ | `nats://localhost:4222`(イベントを運ぶ NATS。server と worker が使う。worker には JetStream が要る) |
| `EVENT_BUS_STREAM_REPLICAS` | いいえ | `1`(worker が作る出来事の stream を写す nats-server の数。1〜5。NATS がクラスタなら台数にする) |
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
