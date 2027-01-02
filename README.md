# relaydesk
A self-hosted task manager with workspaces, projects, milestones and AI agents that pick up tasks and open pull requests

## ローカルでの起動

必要なもの: [mise](https://mise.jdx.dev/)、Docker。

```bash
mise install        # Go と gotestsum を入れる
mise run up         # Postgres・Zitadel・NATS・Garage を起動し、.env.idp(AUTH_*)の生成と添付のバケットの用意をする
mise run server     # API サーバを起動する(:8090)
mise run worker     # ワーカーを起動する(ルールを動かすのに要る)
mise run agent      # エージェントの run を進める agent を起動する(ANTHROPIC_* が要る)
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
- 出来事を受けて、有効なルールを実行する。1 つの出来事でルールが行える操作(アクション × 対象のタスク)は合わせて 200 件までで、収まらないルールは何も変えずに「失敗しました」と実行の記録に残る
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

`v*` のタグを push すると `ghcr.io/kukv/relaydesk:<version>` と、エージェントの作業場所の既定のイメージ `ghcr.io/kukv/relaydesk-sandbox:<version>`(`docker/sandbox/Dockerfile`)が公開される。モードは引数で渡す。

```bash
docker build -t relaydesk:dev .
# 環境変数が要る(下の表)。AUTH_* は .env.idp、DATABASE_URL と EVENT_BUS_URL は localhost の例
docker run --rm --env-file .env.idp \
  -e DATABASE_URL='postgres://relaydesk:relaydesk@localhost:5432/relaydesk?sslmode=disable' \
  -e EVENT_BUS_URL='nats://localhost:4222' \
  relaydesk:dev server   # または worker・agent・mcp(mcp の環境変数は下の「MCP」)。引数なしは使い方を出して終了コード 2
```

エージェントの認証を API キーから WIF(Workload Identity Federation)に替えた版へ上げるときも、古い版と新しい版の server・worker を同時に動かさない(古い版は、移行で消える `agents.api_key` の列を読み書きする)。

レビュー用の GitHub App(下の「レビュー用の App」)は、すべての server と worker を新しい版に上げてから登録する。登録がある間に古い版(0.0.13 以前)を動かすと、実装用とレビュー用の App を取り違え、新しく起動した古い版は起動に失敗する。古い版に戻すときは、先にレビュー用の App の登録を消す(実装用の登録を消しても、レビュー用の登録は残る)。

エージェントの自動レビュー(下の「自動レビュー」)の入った版へ上げるときは、server をすべて新しい版に入れ替えてから、worker を上げる。前の版は新しいモード(レビュー)と依頼の種類を読めず、その run のあるタスクの run の取得が失敗する。動いている run が無いときに行う。worker をすべて新しい版に上げ終えるまで、「自動レビュー」のレビュー役を選ばず、「レビュー」のモードでメンションしない(古い worker はレビューの run を読めない)。

自動レビューの入った版から前の版へ戻すときは、先に設定 → エージェントの「自動レビュー」でレビュー役を「なし」にし、終わっていないレビューの流れと run を止める。そのうえで、新しい値の入った run の行(モードが review のものは explore に、終わり方が review_unavailable のものは canceled_by_user に、まだ消化していない新しい種類の依頼は comment に)を書き換える。前の版は新しい値の入った run の行を読めない。

GitHub 連携の入る前の版から上げるときは、古い版と新しい版の worker・server を同時に動かさない(Kubernetes なら `strategy: Recreate` にするか、先に古いものを 0 台にしてから新しいものを起動する)。新しい worker は起動時に、既存のワークスペースへ GitHub 連携の既定のルールを足す。古い版はそのルールを読めない。

agent モードの入った版へ上げるときは、agent を同時に起動する。新しい worker は run を進めないので、agent が無いと run は待機のまま残る。入れ替えの途中で古い worker と agent が同時に動いても、run のループは同じロックを取り合うので二重に進まない。WIF の federation rule の subject は agent の ServiceAccount に合わせる。agent は worker と別の ServiceAccount(WIF の設定の例では `relaydesk-agent`)を使うので、worker に付けていたものを agent の Pod と ServiceAccount へ移す。作業場所の namespace の RoleBinding、トークンの投影と `ANTHROPIC_*`・`SANDBOX_NAMESPACE` の環境変数、`api.anthropic.com` と GitHub Actions のジョブのログの転送先への外向きの通信の許可が対象。subject を替えると、古い worker が進めている run は `auth_failed` で終わる。subject の変更と新しい版の配備は、動いている run が無いときに続けて行う。subject を替えてから新しい Pod が起動し終えるまでは、エージェントにメンションしない(その間に待機に入った run は古い worker が拾い、`auth_failed` で終わる)。

## リバースプロキシ

画面はワークスペースの変更を SSE(`GET /api/workspaces/{workspaceId}/events`)で受ける。前にリバースプロキシを置くときは:

- この経路のレスポンスをバッファリングしない(server は `X-Accel-Buffering: no` を返すので、nginx はそれに従う。ほかのプロキシは設定で止める)
- 読み取りのタイムアウトを 25 秒より長くする(server は 25 秒ごとにコメント行を送り、接続は最長 15 分で server から閉じる)
- 購読の数は、利用者 1 人あたり 10 本、1 つの server のプロセス全体で 500 本までに絞る。超えた接続は `429`(本文はテキスト)で断り、画面は待ち時間を延ばしながら再接続する。プロキシ側で 429 を別の応答に置き換えない

## DB の接続の上限

server・worker・agent・mcp の全 Pod が、同じ Postgres の接続枠を分け合う。1 プロセスが開く DB の接続は、どのモードも既定で最大 7 本(上限に達した要求は、空いた接続を待つ)。server・worker・agent は `DATABASE_MAX_OPEN_CONNS`(4〜100)で変えられる。mcp は同時に処理する要求の数から決まるので、7 本のまま変えられない。

worker は advisory lock(送信箱・GitHub の取り込み・GitHub のポーリング)で最大 3 本を、agent は 1 本を、ロックを持つ間ずっと占めるので、残りで処理する。

- 全 Pod の上限の合計が、アプリのロールが使える接続の数に収まるようにする。使える数は、`max_connections` から予約分(`superuser_reserved_connections` など)と運用ツールの分を引いた数
- Pod の数には、ローリング更新で一時的に増える分を含める。4 つのモードが 2 台ずつで `maxSurge: 1` なら 12 Pod で 84 本。`maxSurge` は終了処理中の Pod を数えないので、入れ替えが重なるとこれより増える。余裕が無ければ `DATABASE_MAX_OPEN_CONNS` を下げるか、`max_connections` を上げる
- CNPG の managed roles でロールに `connectionLimit` を付けるなら、そのロールで繋ぐ Pod の上限の合計以上にする(mcp の `relaydesk_mcp` は「MCP」の節の「構成と環境変数」)

## GitHub 連携

プルリクエストをタスクに紐づけ、ルール(PR の作成・マージ・クローズ・レビュー)を動かせる。GitHub App はワークスペースごとに、PR を取り込み・作る実装用の App を 1 つ持ち、レビューを書くためのレビュー用の App を 1 つ足せる(任意)。どちらも管理者が設定の画面から作る。この文書で単に「App」と書くときは、実装用の App を指す。環境変数で渡すのは `PUBLIC_URL` と `SECRET_ENCRYPTION_KEY` の 2 つで、下の 2 つは接続先の差し替え用。

| 名前 | 必須 | 例 |
| --- | --- | --- |
| `PUBLIC_URL` | GitHub 連携を使うなら `SECRET_ENCRYPTION_KEY` と一緒に | `https://relaydesk.example.com`(relaydesk の公開 URL。末尾の `/` は除く) |
| `SECRET_ENCRYPTION_KEY` | GitHub 連携を使うなら | 32 バイトを標準の base64 にした値(例: `openssl rand -base64 32`) |
| `GITHUB_API_URL` | いいえ | `https://api.github.com` |
| `GITHUB_WEB_URL` | いいえ | `https://github.com` |

- server・worker・agent のすべてに `PUBLIC_URL` と `SECRET_ENCRYPTION_KEY` を渡す。`SECRET_ENCRYPTION_KEY` は server・worker・agent で同じ値にする。違うと、server が保存した秘密を worker・agent が開けず、配信の取り込みとポーリング、エージェントの GitHub の道具(clone・push・PR の作成など)が失敗する
- `PUBLIC_URL` と `SECRET_ENCRYPTION_KEY` がどちらも無ければ GitHub 連携は無効(`/webhooks/github/` の下は 404 で、画面にも出ない)。GitHub 連携には両方が要る。`PUBLIC_URL` だけがある、または鍵が 32 バイトでなければ、起動に失敗する
- `SECRET_ENCRYPTION_KEY` は、実装用とレビュー用の 2 つの App の秘密(Client secret・秘密鍵・Webhook secret)を DB に置くときの暗号化に使う。この鍵を失うと保存した秘密を開けないので、ワークスペースの App を両方とも、それぞれの登録を消して作り直す(片方の登録を消しても、もう片方は残る)。GitHub の App そのものは作り直さなくてよい。登録を消した後に、GitHub で新しい秘密鍵を作り、「既存の App を使う」で同じ App を登録し直せる(下の「既存の App を使う」)。エージェントの認証には使わない(下の「エージェント」)
- `GITHUB_API_URL`・`GITHUB_WEB_URL` は GitHub Enterprise やテストで接続先を差し替えるときだけ設定する
- 以前の `GITHUB_APP_*` と `GITHUB_WEBHOOK_SECRET` は使わない(渡しても読まない)

### App の作成とインストール

ワークスペースの管理者が、設定 → GitHub 連携で「組織 / 個人」・組織名・App の名前を入れて「GitHub で作成」を押す。relaydesk が GitHub App Manifest を GitHub へ送り、GitHub の画面で承認すると relaydesk に戻って App が登録される。

- App は private(作ったアカウントの組織・個人だけが入れられる)。権限(Pull requests・Contents は Read and write、Checks・Commit statuses・Actions・Issues・Metadata は Read-only。Workflows は与えない)と購読するイベント(`pull_request`・`pull_request_review`・`check_suite`・`status`)、Webhook の URL は relaydesk が埋めるので、GitHub の画面で設定しなくてよい
- 1 つのワークスペースに実装用の App は 1 つ。すでにあるときは作れない。「登録を消す」で relaydesk の登録を消せる(GitHub 側の App は残るので、GitHub の設定から消す)
- PR へコメントを書くため、Pull requests の権限は書き込み。以前に作った App は、GitHub の App の設定で Pull requests を Read and write に上げ、組織のインストールの更新を承認する。新しい版を動かす前に済ませる(権限が無いと、コメントの書き込みは失敗してログに残るだけで、取り込みとルールは止まらない)
- エージェントがブランチを push して PR を作るため、Contents は書き込み、Actions は読み取り。以前に作った App は、GitHub の App の設定で Contents を Read and write に、Actions を Read-only に上げ、インストールの更新を承認する
- Issue をタスクに取り込むため、Issues は読み取り。以前に作った App は、GitHub の App の設定で Issues を Read-only にし、インストールの更新を承認する(承認するまでは、Issue の一覧と取り込みが権限の不足で失敗する)
- GitHub で App を改名してもよい(レビュー用も同じ)。relaydesk の登録は、エージェントがレビューを書く・読むときと、設定の「GitHub 連携」を開いたとき(1 分に 1 回まで)に GitHub から読み直し、今の名前と URL に変わる。登録し直さなくてよい
- 作った App は、同じ画面の「組織に入れる」から GitHub のインストールの画面へ進んで入れる。App を作ったアカウントのインストールだけが記録される

#### 既存の App を使う

GitHub で作ってある App を使うときは、同じ画面で「既存の App を使う」に切り替え、App ID(GitHub の App の設定の General にある)と、App の設定の Private keys で作った秘密鍵の `.pem` を選んで「登録する」を押す。

- 登録すると、relaydesk が App の Webhook の URL と秘密を relaydesk の値に書き換える。ほかの場所で使っている App を登録すると、そちらの Webhook は止まる。1 つの App は 1 か所(1 つのワークスペースの、実装用かレビュー用のどちらか)にしか登録できない
- Webhook の有効・無効と購読するイベントは relaydesk から変えられないので、GitHub の App の設定で Webhook を Active にしておく
- 要る権限は Manifest で作る App と同じ(Pull requests・Contents は Read and write、Checks・Commit statuses・Actions・Issues・Metadata は Read-only。イベントは Pull request・Pull request review・Check suite・Status)。足りなければ、足りないものが画面に出て登録できない
- レビュー用の App も、「レビュー用の App」の節で同じように登録できる。要る権限は Pull requests が Read and write、Contents・Metadata が Read-only。持ち主は実装用の App と同じにする。レビュー用は Webhook を使わないので、Webhook には触らない

#### 鍵が漏れたら

App を作り直さず、秘密鍵を入れ替える。登録・インストール・紐づけ・履歴はそのまま残る。

1. GitHub の App の設定の Private keys で「Generate a private key」を押し、新しい鍵の `.pem` を手に入れる
2. relaydesk の設定 → GitHub 連携(レビュー用なら「レビュー用の App」の節)で「鍵を入れ替える」を押し、その `.pem` を選んで「入れ替える」を押す
3. 済んだら出る「App の設定を開く」から GitHub の App の設定へ進み、古い鍵を消す

- 実装用の App では、Webhook の秘密も作り直して GitHub に設定する。入れ替えの間に届いた配信は断られるが、5 分ごとのポーリングで拾われる
- client secret は relaydesk では使っていない。漏れたときは GitHub の App の設定で取り消す
- 発行済みのインストールのトークンは、期限(最長 1 時間)まで有効なまま残る

### レビュー用の App

エージェントのレビューを、PR を出す実装用の App と別の名前で書くための、2 つ目の App。エージェントの自動レビュー(下の「自動レビュー」)と、人が頼んだレビューは、この App の名前で書かれる。実装用の App で代わりに書くことはしないので、レビュー用の App が無い、または PR のリポジトリに入っていなければ、レビューは書かれない。作らなくても、ほかの機能は変わらない(レビュー役が「なし」の間は、エージェントは今までどおりに動く)。

| | 実装用の App | レビュー用の App |
| --- | --- | --- |
| 役割 | PR の取り込み、ブランチの push、PR の作成、紐づけのコメント | レビューを書く |
| 権限 | Pull requests・Contents は Read and write、Checks・Commit statuses・Actions・Issues・Metadata は Read-only | Pull requests は Read and write、Contents・Metadata は Read-only |
| Webhook・イベント | 使う | 使わない |

実装用の App を作った後に、管理者が設定 → GitHub 連携の「レビュー用の App」で名前(既定は `<実装用の名前>-reviewer`、34 文字まで)を確かめて「レビュー用の App を作る」を押す。GitHub の画面で承認すると relaydesk に戻って登録されるので、同じ節の「組織に入れる」から実装用と同じアカウント(組織か個人)に入れる。実装用だけが入っているアカウントは「まだ入っていません」と出る。

- 実装用の App があるときだけ作れる。持ち主のアカウントは実装用と同じに限り、違うと登録できない
- 「登録を消す」で、レビュー用の登録だけを消せる。実装用の登録を消しても、レビュー用の登録は残る。どちらも GitHub 側の App は残るので、GitHub の設定から消す
- 実装用の登録が無い間は、レビュー用の App は使われない。同じ持ち主のアカウントで実装用を登録し直すと、レビュー用は作り直さずに使える。違う持ち主で登録し直したときは使えないので、レビュー用の登録を消して作り直す
- 同じ画面の「レビューを読む App」は別のもので、エージェントが読んでよいレビューの書き手を決める(下の「エージェントが読むレビュー」)

### 紐づけの種類と PR へのコメント

PR とタスクの紐づけには種類がある。PR のタイトル・本文・ブランチ名にあるタスクのキーから、relaydesk が紐づける。

- 閉じる(`closes`、既定): キーだけを書いたとき。ブランチ名のキーと手動の紐づけも閉じる。ルール(PR の作成・マージ・クローズ・レビュー)が動き、「紐づく PR がすべてマージ済み」にも数える
- 参照(`refs`): `Refs`・`References`・`Related to`・`Relates to`・`Part of`(大文字小文字を区別しない。後ろに `:` を付けてもよい)の後ろ(間に空白・改行があってもよい)の最初のキー。そのキーの後ろは、同じ行で空白・タブ・`,`・`、` で区切って続くキーも参照で、改行で終わる。キーは `` `KEY` `` や `[KEY](…)` のように囲んで書いてもよい。同じタスクに閉じるの書き方もあれば閉じるになる。参照の紐づけはルールを動かさず、「すべてマージ済み」にも数えない。タスクの画面には「参照」のバッジが出る

非公開プロジェクトのキーで紐づくのは、次のどちらかの PR だけ。公開リポジトリには誰でも PR を出せるので、外部の人が、キーを書くだけで非公開のタスクを動かしたり、キーがあるかを確かめたりできないようにする。

- そのプロジェクトに登録した「作業するリポジトリ」(下の同じ名前の節)の PR。作者は問わないので、外部の人の PR も紐づく
- リポジトリに書き込める人(write・maintain・admin)が作った PR。GitHub で確かめる(App の権限は Metadata の読み取りで足りる)。本文を直した人ではなく、PR の作者で決める

どちらでもない PR のキーは、無いキーと同じに扱い、履歴・ルール・コメントのどれにも出さない。ボットの PR(Renovate や、エージェントが別のプロジェクトのリポジトリに出したもの)は書き込める人に入らないので、作業するリポジトリに登録するか、手動で紐づける。すでに紐づいた PR は、プロジェクトを非公開にした・作者が書き込めなくなった後も紐づいたままで、状態の変化も届く。外すときは手動で外す。公開プロジェクトのキーと手動の紐づけ、Renovate の自動修正は、この条件を受けない。

作者を確かめるときに GitHub が一時的に失敗したら(5 秒で返らないときも)、配信の取り込みを間を空けて試し直す。試し直しが尽きたとき(合わせて 5 回、約 1 分半)と、App の権限の不足などで確かめられないときは、worker のログに `cannot check pull request author` を残し、非公開プロジェクトには紐づけずに残りを取り込む。公開プロジェクトのタスクへの変化とコメントは失われない。

このとき紐づかなかった書き込める人の PR は、GitHub が戻った後の次の配信(push・編集・レビューなど)か、ポーリングで紐づく。ポーリングは最近更新された PR だけを読み直すので、その後動かない PR は手動で紐づける。

後から紐づいたタスクで「PR の作成」のルールが動くのは、PR の編集か下書きの解除で紐づいたときと、relaydesk がまだ取り込んでいない最近の PR をポーリングが最初に取り込んだときだけ。push やレビューの配信で先に紐づくと動かず、後のポーリングでも動かないので、ステータスは手で直す。

PR が開いている間(下書きを含む)に Webhook の配信または手動で紐づけが足されると、relaydesk は PR に 1 件のコメントを書く。紐づいたタスクのキーとリンク(`<PUBLIC_URL>/w/<ワークスペース>/tasks/<キー>`。タイトルは載せない)を並べる。コメントができた後は、紐づけや種類が変わるたびに同じコメントを更新する。ポーリングだけではコメントを作らない。書き込みは worker が非同期で行い、失敗は最大 10 回まで間を空けて再試行する。404・呼び出しの上限以外の 4xx(権限不足など)はログに残して捨てる。取り込みとルールは、コメントの書き込みを待たない。

### エージェントが読むレビュー

エージェントが PR を読むとき、渡すレビューと行ごとのコメントは、次の人と App が書いたものだけ。公開リポジトリには誰でもレビューを書けるので、外部の人の文がエージェントへの指示にならないようにする。

- リポジトリに書き込める人(write・maintain・admin)。読むたびに GitHub で確かめるので、権限を外した人の分は次から渡らない
- ワークスペースの管理者が、設定 → GitHub 連携の「レビューを読む App」に足した App。初めは空で、足すまではボットのレビューは渡らない

App は、名前(`https://github.com/apps/<名前>` の後ろの部分。例: `coderabbitai`)を入れて「追加」を押すと足せる。先に「組織に入れる」で relaydesk の App を組織に入れておく。メンバーは一覧を見るだけで、足す・外すのは管理者だけ。

- 渡さなかったレビューは、件数だけをエージェントに伝える
- 許可した App の文の中身は検査しない。App が外部の人の文を引用すると、それもエージェントに届く
- GitHub Copilot のレビューは、`copilot-pull-request-reviewer` の名前で足せる
- 公開リポジトリのレビューは、作業場所(下の「コードを直す作業場所」)から GitHub へ直に読みに行けば読める。渡されなかったレビューを読みに行かないようエージェントに指示しているが、仕組みでは防いでいない。困るときは、作業場所から GitHub への外向きの通信を止める(clone・fetch もできなくなる)

### Webhook とプロキシ

Webhook の URL は `https://<host>/webhooks/github/<登録 ID>` で、App を作るときに relaydesk が GitHub へ渡す。登録 ID が違う・署名が合わない配信は、どちらも 401 になる。

Cloudflare Access などで画面を守るときは、`/webhooks/github/` の下を Bypass にして、GitHub から届くようにする。`/webhooks/github/` だけを公開するときは、プロキシでもリクエスト本文の大きさを制限するとよい。アプリは、経路の App の登録と署名のヘッダーの形を確かめてから、最大 5 MiB の本文を 30 秒の期限で読む。

受信した配信は DB に書いてから処理する(worker が取り込む)。処理済み・失敗の配信は 7 日、CI の結果は 30 日で、worker が消す。App の作成の途中の記録(GitHub の画面へ進む前に作る、1 時間で失効する記録)も、期限が過ぎたら worker が消す。取りこぼした配信は、worker が 5 分ごとのポーリングで補う。

## エージェント

AI エージェントをワークスペースのメンバーとして登録できる。エージェントは、メンションされたタスクについて読み・コメントし・タイトル、本文、ステータス、担当者を直せる。作業場所(下の「コードを直す作業場所」)を設定すると、作業するリポジトリのコードを直してブランチを push し、PR を出せる。

エージェントは、Anthropic の Workload Identity Federation(WIF)で認証する。エージェントごとの API キーは持たず、デプロイ全体で 1 つの設定を使う。agent が Kubernetes の投影した ServiceAccount トークンを Anthropic のアクセストークンに交換し、それで API を呼ぶ。

ルール ID と組織 ID が両方そろうと有効になる(`PUBLIC_URL` と `SECRET_ENCRYPTION_KEY` は要らない)。無ければ、設定の「エージェント」に有効でない旨が出て、作成・変更・削除はできず、agent は起動に失敗する(run は待機のまま残る)。無効なあいだは、既にあるエージェントをメンションしても run を立てない(MCP から書いたタスクとコメントでも同じ)。

| 名前 | 必須 | 例 |
| --- | --- | --- |
| `ANTHROPIC_FEDERATION_RULE_ID` | 有効にするなら(server・agent・mcp) | `fdrl_example`(`fdrl_` で始まる) |
| `ANTHROPIC_ORGANIZATION_ID` | 有効にするなら(server・agent・mcp) | Console の組織 ID(UUID) |
| `ANTHROPIC_IDENTITY_TOKEN_FILE` | 有効にするなら agent | `/var/run/secrets/anthropic/token`(server には要らない) |
| `ANTHROPIC_SERVICE_ACCOUNT_ID` | いいえ | `svac_example` |
| `ANTHROPIC_WORKSPACE_ID` | いいえ | `wrkspc_example` または `default`(ルールが Anthropic の複数のワークスペースにまたがるときに指定) |

- 値はアプリの設定として読む。SDK の自動検出は使わないので、`ANTHROPIC_API_KEY` などが環境にあっても無視する
- ルール ID と組織 ID は、片方だけだと起動に失敗する。任意の 3 つは、2 つがそろっていないときに設定しても失敗する
- トークンのファイルは交換のたびに読み直す。投影トークンがローテーションされても、そのまま追従する。パスが空だと agent は起動に失敗する。ファイルが無い・読めないときは起動するが、run が `auth_failed` で終わる
- 以前の API キーは使わない。移行で `agents.api_key` の列は消え、古いキーは捨てられる(バックアップは要らない)。画面と API にも API キーの項目は無い

- ワークスペースの管理者が、設定 → エージェントで作成・変更・削除する。項目は名前(メンションに使う。英小文字・数字・`-` の 32 文字まで。ワークスペース内で一意)、表示名、モデル、指示文(役割の説明。2 万文字まで)
- モデルは `claude-opus-5-6`・`claude-sonnet-5-6`・`claude-opus-5-5`(既定)・`claude-sonnet-5-5`・`claude-haiku-5-5`・`claude-fable-5-2` から選ぶ
- エージェントは役割 `member` のワークスペースのメンバーになる。非公開プロジェクトには、直接の参加者として足すと見える(チームには入らない)。エージェントを消すと、メンバーの登録とプロジェクトの参加も消える。担当者や履歴に残った ID はそのまま残る
- 人のメンバーの API(`/members/{principalId}`)では、エージェントの役割を変えたり外したりできない(エージェントは設定の「エージェント」から変える・消す)

### メンションしたときの動き

エージェントが動く(run が立つ)のは、タスクのプロジェクトを見られるエージェントを新しくメンションしたときだけ。例外は、設定で自動レビューを有効にしたときにサーバーが立てる、レビューとその指摘を直す run(下の「自動レビュー」)。

- 対象は、コメントの作成、タスクの作成、タスクの本文の編集(編集では、新しく足したメンションだけ)
- コメントの編集・タスクの複製・ルール・エージェント自身が書いた文のメンションでは動かない
- 非公開プロジェクトのタスクでは、エージェントが直接の参加者であるときだけ動く
- 同じタスクでそのエージェントの run が動いている(待機・実行中)ときにメンションすると、新しい run は立てず、動いている run への追加の依頼になる

run が始まると、エージェントが担当者に加わり、ステータスは未着手(backlog・not_started)のときだけ進行中の既定のステータスになる。進行中より先のタスクは戻さない。

- エージェントが使える道具は、タスクを読む、コメントする、タイトル・本文・ステータス・担当者を変える。作業場所を設定すると、作業するリポジトリの一覧・clone・コマンドの実行・ファイルの読み書き・ブランチの push・PR の作成も使える
- 子タスクで Edit の run を頼んだとき、その子タスクをブロックしているタスクに「完了」の分類でないものがあれば、着手せずに中止にし、残っている前提をコメントで知らせる(担当者とステータスは変わらない。ほかのプロジェクトの前提は件数だけを出す)。前提が完了してから、もう一度メンションすると着手する。Explore の run は止めない
- 完了するとタスクに要約のコメントを書く。失敗(トークン・時間の上限、月の予算の使い切り、WIF の認証の失敗、モデルの応答の問題、依頼した人がタスクを編集できなくなった・無効にされたなど)のときは理由をコメントする。依頼した人が有効でタスクを編集できるかは、run を進める 1 手ごとに確かめ直し、モデルや時間のかかる道具を呼ぶ間も数秒ごとに確かめて、できなくなっていれば呼び出しを取り消して止める
- run の間(待機・CI 待ち・確認待ちを含む)にタスクを別のプロジェクトへ移すと、元のプロジェクトのリポジトリを扱い続けないよう、run を中止にして、わけをコメントする。実行中は数秒以内、CI 待ちは次の見回り(30 秒ごと)、確認待ちは返事が来たときに止まる(子タスクの提案の承認は、移した先でもそのまま通り、子タスクは移した先にできる)。自動レビューの流れも、次の見回りで終えて次の run を立てない。続けるときは、もう一度メンションする。push 済みのブランチと PR は残る
- そのほかの中止(タスクを編集できる人が止めた、エージェントが消された、エージェントがタスクを見られない・編集できなくなった)のときはコメントしない
- run のトークンの上限は、設定 → エージェントのページでワークスペースごとに決める(既定 2,000,000、100,000〜100,000,000。キャッシュの読み取りは 1/10 に数える)。モデルを呼ぶ前に「今の使用量 + 次の 1 回の見積り(直前の応答の使用量 + 出力の上限 64,000)」が上限を超えるなら、呼ばずに止める。そのため実効の上限は 64,000 以上低くなる(最小の 100,000 では 1〜2 回の呼び出しで止まる)。時間の上限は 2 時間
- ワークスペースの月(UTC の暦月)のトークンの予算も同じページで決める(既定 20,000,000、1,000,000〜10,000,000,000。数え方は run の上限と同じ)。run を始めるときとモデルを呼ぶたびに、今月の使用量に次の 1 回の見積りを足して予算を超えるなら止める。同時に動く run の呼び出しの分だけ、予算をわずかに超えることがある。中止や通信の失敗で途中で切れた呼び出しも、それまでの分(出力は見積り)を今月の使用量に数える。今月の使用量は同じページに出る
- 設定 → 使用量で、月(UTC の暦月)ごとのトークンの使用量を、合計・エージェントごと・タスクごと(多い順に 20 件)に見られる。メンバーなら誰でも見られるが、見られないプロジェクトのタスクは名前を出さず「その他」にまとめる。消したタスクも「その他」、消したエージェントは「削除したエージェント」に入る。中止や失敗で記録に残らなかった呼び出しの分は入らないので、エージェントのページの今月の使用量より少ないことがある
- 中止は、タスクのタイムラインの run のカードから、タスクを編集できる人が行う
- agent が同時に動かす run は 4 つまで。ワークスペースごとの同時に動かす run の数(既定 2、1〜4)も同じページで決める。メンションは拒まずに run を待機に積み、agent は実行中の run を先に、次にワークスペースごとの作成順で、ワークスペースの間で公平に拾う。run の変化は SSE の `agent_run.changed` で画面へ届く

デプロイ側の要件がふたつある。

- agent から `api.anthropic.com` へ外向きに通信できること
- agent に WIF の設定(上の表のルール ID・組織 ID・トークンのファイル)を渡すこと。無いと agent は起動に失敗し、run は待機のまま残る

### 自動レビュー

エージェントが出した PR を、CI が通った後に別のエージェント(レビュー役)がレビューし、直すべき指摘があれば PR を出したエージェントが直す。設定 → エージェントの「自動レビュー」で、管理者がレビュー役と行数の上限を決める(メンバーは読むだけ)。レビュー役の既定は「なし」で、「なし」の間は何も動かない。

- **レビュー役の決め方**: 先にレビュー用の App(上の「レビュー用の App」)を作る。無い間は、レビュー役を新しく選べない(「なし」へ戻すことと、上限だけを変えることはできる)。レビュー役は、PR を出したエージェントと別のエージェントにする。非公開プロジェクトでは、レビュー役をプロジェクトの参加者に足す。足さないときは、そのプロジェクトでは何も書かずに始めない。レビュー役のエージェントを消すと「なし」に戻る
- **始まる条件**: Edit の run が完了で終わり、その run で新しい PR を出したとき。次のすべてに当てはまる PR を見る。PR が開いている、タスクに紐づいている、変更の行数が上限以内、CI が通った(5 分待っても CI が 1 つも無ければ、CI の無いリポジトリとして進める。30 分で終わらなければ外す)、PR のリポジトリにレビュー用の App が入っている。1 つの run が出した複数の PR は、条件を満たしたものをまとめて 1 つのレビューの run で見る。流れの中の run が新しい PR を出しても、新しい流れは始めない
- **行数の閾値**: 追加と削除の合計で、1〜100,000(既定 1,000)。上限ちょうどは見る。効くのは自動の 1 回目だけで、人が頼んだレビューには関係しない
- **回数**: レビューは 1 つの流れで 2 回まで(2 回目は、直した後の確認)、修正は 1 回まで。直すべき指摘が無ければ、1 回で終わる。流れは、指摘が無い、2 回目が終わった、修正が push されなかった、run が完了以外で終わった、人が止めた、次に動かすエージェントが消えたなどで終わる
- **外れる PR**: 大きすぎる、CI が失敗した・30 分で終わらない、タスクに紐づかない、レビュー用の App が入っていない、1 つのリポジトリで一度に見られる PR は 1 つ、レビューが書かれなかった、修正が push されなかった。閉じた・マージされた PR は黙って外す。見る PR が残らなければ流れを終え、外した理由(閉じた PR を除く)を流れの終わりのコメントに書く
- **レビューの書き方**: レビューの種類は「コメント」だけで、承認や変更の要求はしない。レビューはレビュー用の App の名前で付く。「直すべき」と「任意」の指摘の件数は、タスクの run のカードに出る
- **通知**: 続きがあるコメントには依頼者のメンションを付けず、流れが終わったときだけメンションする。人が流れをやめたときと、PR がマージされたか閉じられただけで見る PR が残らなかったときは、コメントを付けないので、メンションもしない
- **画面**: タスクに、待っている流れ(「CI が通ったらレビューします」など)が出て、タスクを編集できる人は「やめる」で流れを止められる(コメントは付かない)。run のカードには、自動レビューの run とレビューの指摘を直す run の印が付く
- **人が頼む方法**: レビュー役に限らず、どのエージェントでも、メンションのときのモードで「レビュー」を選ぶと、上限に関係なくレビューする。設定で決めたレビュー役だけは、コメントでメンションしたときの既定のモードが「レビュー」になる。タスクの本文でメンションしたときは、レビュー役でも Edit になる。見るのは、そのタスクの run が出し、タスクに紐づいた開いている PR だけ。CI の結果は待たない。その後は自動のときと同じに、修正と確認まで進む(PR を出したエージェントが 2 つ以上いるときは、レビューだけ行い、修正は自動では始めない)。レビュー用の App が無いか PR のリポジトリに入っていなければ、モデルを呼ばずに、その旨をコメントして終える

### WIF の設定

Anthropic の「Use WIF with Kubernetes」に沿った設定の例。名前空間は `relaydesk`、ServiceAccount は `relaydesk-agent` とする。

1. agent の Pod に、`audience` を付けた ServiceAccount トークンを投影する。`audience` は、手順 3 のルールと同じ値にする

   ```yaml
   spec:
     serviceAccountName: relaydesk-agent
     containers:
       - name: agent
         env:
           - name: ANTHROPIC_FEDERATION_RULE_ID
             value: fdrl_example
           - name: ANTHROPIC_ORGANIZATION_ID
             value: 00000000-0000-0000-0000-000000000000
           - name: ANTHROPIC_IDENTITY_TOKEN_FILE
             value: /var/run/secrets/anthropic/token
         volumeMounts:
           - name: anthropic-token
             mountPath: /var/run/secrets/anthropic
             readOnly: true
     volumes:
       - name: anthropic-token
         projected:
           sources:
             - serviceAccountToken:
                 audience: https://api.anthropic.com
                 expirationSeconds: 3600
                 path: token
   ```

   server と mcp には `ANTHROPIC_FEDERATION_RULE_ID` と `ANTHROPIC_ORGANIZATION_ID` だけを渡す
2. Claude Console の Workload identity で、federation issuer を登録する。issuer の URL は `kubectl get --raw /.well-known/openid-configuration | jq -r .issuer` で分かる。クラスタが外から見えないときは、URL の代わりに JWKS を inline で登録する(`kubectl get --raw /openid/v1/jwks` の `keys` の配列)。クラスタが ServiceAccount の署名鍵を替えたら、JWKS を貼り直す
3. 同じ画面の「発行者」で、「トークンの 1 回限りの使用を強制(JTI リプレイ保護)」をオフにする。agent はアクセストークンの期限(既定 10 分)が来るたびに、同じ投影トークンで交換し直す。kubelet が投影トークンを書き換えるのは期限の 8 割ほどが過ぎてからなので、オンのままだと 2 回目の交換が拒否され、run が `auth_failed` で止まる。「トークンの最大有効期間」は投影トークンの `expirationSeconds` 以上にする
4. サービスアカウントを作る。役割は「開発者」にする(「管理者」にしない)。Anthropic のワークスペースは relaydesk 専用のものを作って選ぶとよい(使用量と費用を分けて見られ、ワークスペースに使用額の上限をかけられる)。Default のワークスペースが外せなくてもよい。トークンが使うのは、次のルールで選んだワークスペース
5. federation rule を作る。「サブジェクトパターン」に `system:serviceaccount:<名前空間>:<ServiceAccount>` をそのまま入れる(末尾に `*` を付けなければ完全一致で照合する。`*` は使わない)。「期待されるオーディエンス」は投影トークンと同じ値、「対象」は手順 4 のサービスアカウント、「ワークスペース」は relaydesk に使うものだけ、OAuth スコープは `workspace:developer`、トークンの有効期間は既定の 10 分。API で作るときの例:

   ```json
   {
     "name": "relaydesk-agent",
     "issuer_id": "fdis_example",
     "match": {
       "subject_prefix": "system:serviceaccount:relaydesk:relaydesk-agent",
       "audience": "https://api.anthropic.com"
     },
     "target": { "type": "service_account", "service_account_id": "svac_example" },
     "workspace_id": "wrkspc_example",
     "oauth_scope": "workspace:developer",
     "token_lifetime_seconds": 600
   }
   ```

6. できたルールの ID(`fdrl_` で始まる)と組織 ID を、環境変数に入れる。サービスアカウントやワークスペースを明示するときは `ANTHROPIC_SERVICE_ACCOUNT_ID`・`ANTHROPIC_WORKSPACE_ID` も渡す

トークンの交換が拒否された・トークンのファイルを読めない・API が 401 を返したときは、run が理由 `auth_failed` で終わり、タスクに WIF の設定を確かめるよう求めるコメントが付く。上の設定(audience・サブジェクトパターン・JTI リプレイ保護・JWKS・ファイルのパス)を見直す。古い run には、以前の理由 `api_key_invalid`・`api_key_missing` が残っていることがある。

### 作業するリポジトリ

プロジェクトの持ち主が、プロジェクトの設定で「作業するリポジトリ」を登録する。エージェントがコードを直す先で、GitHub 連携でワークスペースの GitHub App を作り、組織に入れておく必要がある。

- 候補は、ワークスペースの GitHub App のインストールから見えるリポジトリ。App が無い・GitHub 連携が無効なときは登録できない
- 登録するときに説明(前後の空白を除いて 1〜200 文字)を書く。サンドボックスのイメージ(例: `ghcr.io/your-org/sandbox:latest`)は任意で、空なら既定を使う
- GitHub 側でリポジトリが消えても、登録は残る
- GitHub App を作り直した・入れ直したときは、次にエージェントがそのリポジトリを使うときに、登録が今の App に自動でつなぎ直る(App をそのリポジトリに入れておく)

### コードを直す作業場所

agent に `SANDBOX_NAMESPACE` を渡すと、エージェントは run ごとの作業場所(Kubernetes の Pod)で、作業するリポジトリを clone してコマンドを動かし、コミットを GitHub に push して PR を出せる。渡さなければ、道具はタスクとコメントのものだけになる。

| 名前 | 必須 | 既定値 / 例 |
| --- | --- | --- |
| `SANDBOX_NAMESPACE` | 作業場所を使うなら agent | `relaydesk-sandbox`(作業場所の Pod を立てる namespace) |
| `SANDBOX_DEFAULT_IMAGE` | いいえ | `ghcr.io/kukv/relaydesk-sandbox:<agent の版>`(版を埋めずにビルドしたときは `latest`)。作業するリポジトリにイメージが無いときと、取得用のコンテナに使う |
| `SANDBOX_MAX_PODS` | いいえ | `3`(1〜100)。作業場所の Pod を同時に持てる数。作業場所の namespace の ResourceQuota の Pod の数に合わせる。実行中と CI 待ちの run がこの数に達していれば、待機の run は空くまで待つ |

- 作業場所を使うには GitHub 連携(`PUBLIC_URL`・`SECRET_ENCRYPTION_KEY`)と WIF の設定も要る。`SANDBOX_NAMESPACE` があるのに GitHub 連携が無効なら、agent は起動しない
- push は agent が GitHub の API で行う。clone・fetch のたびに作る読み取りだけの短命のトークンは、Pod の中の取得用のコンテナにだけ渡す。取得用のコンテナは GitHub からリポジトリの写しを取るだけで、エージェントのコマンドは動かない。エージェントのコンテナにはトークンを渡さず、読み取り専用で載せた写しから clone・fetch する。既定のブランチ・保護されたブランチ(従来のブランチ保護か、PR の必須・更新の制限・マージキューの ruleset の規則があるブランチ)・force になる更新・`.github/workflows/` や AI エージェント向けの指示ファイル(どの階層の `CLAUDE.md`・`CLAUDE.local.md`・`AGENTS.md`・`.mcp.json`、`.claude/`・`.agents/`)や `.env`・`.env.*`(`.env.example`・`.env.sample`・`.env.template` は除く)を変えるコミットは push しない
- 新しいブランチを切って PR を出すのは、プロジェクトに登録したリポジトリだけ。登録していない、タスクに紐づいた PR だけでつながるリポジトリには、その開いている PR(フォークからでないもの)のブランチにだけ push し、新しいブランチも PR も作らない
- 登録していない、タスクに紐づいた PR のリポジトリは、別のプロジェクトがそのリポジトリを登録していて、依頼者がそのどれも見られないときは、clone・checkout・push・PR の読み取りのどれにも使えない(非公開プロジェクトから別のプロジェクトへ移したタスクで、元のプロジェクトから外れた人が、紐づけだけで元のリポジトリに届かないように)。断る文は、紐づけの無いリポジトリと同じで、見られないプロジェクトに登録があることは明かさない。どのプロジェクトも登録していないリポジトリは、今までどおり使える
- push するコミットは、agent が GitHub の API で作り直す。書き手(author・committer)は渡さないので、コミットは App の bot の名前と作り直した時刻になり、GitHub が bot として署名する(Verified。署名を求めるブランチの規則も通る)。作業場所のコミットの書き手と時刻は引き継がない
- agent は run が終わると Pod を消す。消し損ねた Pod も、run のロックを持つ agent が、ロックを取ったときと 5 分ごとに消す
- CI を待つ run(状態 `waiting_ci`)は、作業場所の Pod と push の権利を持ったまま、ワークスペースの同時実行数に数えない。CI 待ちは 1 回 30 分まで、run は CI 待ちを含めて 2 時間まで続く。その間も Pod は残るので、作業場所の namespace の ResourceQuota は、同時実行数より多くの Pod が並ぶことを見込んで決める

デプロイ側の要件:

- 作業場所の専用の namespace を用意する。relaydesk は、その namespace の、自分のラベル(`app.kubernetes.io/managed-by=relaydesk`)を付けた Pod を、run が終わった・見つからないときに消す。ほかのものと同じ namespace にしない
- その namespace は relaydesk の 1 つのデプロイ(1 つの DB)だけで使う。agent は、自分の DB に run が無いラベル付きの Pod も消すので、別のデプロイ(本番と検証など)と namespace を分け合うと、互いの作業場所を消してしまう
- agent の ServiceAccount に、その namespace で次の権限を与える(Role と RoleBinding)

  ```yaml
  rules:
    - apiGroups: [""]
      resources: ["pods"]
      verbs: ["create", "get", "list", "delete"]
    - apiGroups: [""]
      resources: ["pods/exec"]
      # exec は WebSocket(GET)で繋ぎ、受けないクラスタでは SPDY(POST)に戻る。どちらも通るよう両方を与える
      verbs: ["create", "get"]
  ```

- Pod は 2 つのコンテナからなる。ResourceQuota には、`SANDBOX_MAX_PODS` 倍した下の合計が入るようにする(LimitRange があれば、コンテナごとの値が収まるようにする)。Pod Security の `restricted` で動く

  | コンテナ | cpu(requests / limits) | memory(requests / limits) | ephemeral-storage(requests / limits) |
  | --- | --- | --- | --- |
  | `sandbox`(エージェントのコマンド) | 2 / 2 | 4Gi / 4Gi | 1Gi / 10Gi |
  | `fetcher`(取得用) | 100m / 2 | 256Mi / 2Gi | 1Gi / 10Gi |
  | Pod の合計 | 2100m / 4 | 4352Mi / 6Gi | 2Gi / 20Gi |

  `/workspace` と写しは別々の `emptyDir`(それぞれ 10Gi まで)なので、リポジトリの履歴はノードのディスクを 2 重に使う。Pod の QoS は Burstable なので、ノードのメモリが足りないときは Guaranteed の Pod より先に OOM kill の候補になる
- 取得用のコンテナの無い版から上げるときは、実行中・CI 待ちの run の作業場所が一度だけ作り直される(push していない変更は消え、エージェントに clone し直すよう伝わる)。これも作業場所の消失 1 回と数えるので、すでに 1 回消えていた run は理由 `sandbox_lost` で終わる
- 作業場所の Pod の外向きの通信は、NetworkPolicy などで GitHub とパッケージのレジストリ(Go のモジュール、npm など)だけに絞る。Pod は ServiceAccount のトークンを載せない
- agent から GitHub の API へは、GitHub 連携と同じく外向きに通信できること
- agent から、GitHub Actions のジョブのログの転送先へ外向きに通信できること。転送先は GitHub の `GET /meta` の `domains.actions` にある `productionresultssa*.blob.core.windows.net` と `pipelines*.actions.githubusercontent.com`。無いと `read_job_log` だけが失敗する
- App の権限に Contents の書き込みと Actions の読み取りが要る(上の「App の作成とインストール」)。以前に作った App は、この版を動かす前に GitHub の App の設定で権限を上げ、既存のインストールで更新を承認しておく。承認されていないと、push と PR の作成が権限の不足で失敗する

自分のイメージを使うときは、次を満たす。作業するリポジトリの「サンドボックスのイメージ」はエージェントのコンテナだけに、`SANDBOX_DEFAULT_IMAGE` は取得用のコンテナ(どのリポジトリでも)とイメージを決めていないリポジトリのエージェントのコンテナに使う。取得用のコンテナにはトークンを渡すので、`SANDBOX_DEFAULT_IMAGE` は信頼できるものにする。既定のイメージ(Debian に git・ビルドの道具・Go・Node.js)はすべて満たす。

- GNU coreutils の `timeout`(時間切れで終了コード 124 を返すもの。busybox の `timeout` は違う)と `sh`
- `git`。`SANDBOX_DEFAULT_IMAGE` は 2.32 以上(トークンを `GIT_CONFIG_COUNT` の環境変数で渡し、`GIT_CONFIG_GLOBAL` で利用者の設定を外す)
- `SANDBOX_DEFAULT_IMAGE` には util-linux の `flock` と、github.com の証明書を確かめられる CA 証明書も要る。取得用のコンテナの git は `/etc/gitconfig` も利用者の設定も読まない(プロキシや CA を変えるなら、イメージの環境変数 `HTTPS_PROXY`・`GIT_SSL_CAINFO` で渡す)。ルートのファイルシステムは読み取り専用
- uid 1000 の利用者がいて、`HOME` に書き込める(Pod は uid・gid 1000 で、root でなく動く)
- `/workspace` に uid 1000 が書き込める(Pod は `/workspace` に空のボリュームを載せる)
- `sleep infinity` で待ち続けられる(Pod のコマンド)

Git LFS のファイルは、git-lfs の入ったイメージでも clone のときにはポインタのままになる(写しに LFS の中身は無く、エージェントのコンテナにトークンも無い)。

## MCP

Claude のアプリ(Web・Desktop・スマホ)と、ローカルの AI エージェント(Claude Code・Codex など)が、利用者本人として relaydesk のタスクを読み書きできる。MCP サーバ(`<MCP_URL>/mcp`、Streamable HTTP)と、そのための OAuth 認可サーバ(動的クライアント登録・PKCE S256)は、起動モード `mcp`(`relaydesk mcp`)が持つ。承認画面と接続中のアプリは server の画面にある。

- `mcp` が持つ口は `/mcp`・`/oauth/register`・`/oauth/authorize`・`/oauth/token`・`/oauth/revoke`・`/.well-known/oauth-protected-resource`(と `/.well-known/oauth-protected-resource/mcp`)・`/.well-known/oauth-authorization-server`・`/healthz` だけ。`/api`・`/webhooks`・画面は持たない
- OAuth の発行者は `MCP_URL`、リソースは `<MCP_URL>/mcp`
- 認可の戻り先は、ローカルの loopback(`http://localhost`・`http://127.0.0.1`・`http://[::1]`)と、`https://claude.ai/api/mcp/auth_callback` の完全一致だけ。ほかの戻り先は登録で断る
- クライアントが `<MCP_URL>/oauth/authorize` を開くと、ブラウザは `<PUBLIC_URL>/oauth/consent` の承認画面へ送られる。承認画面は戻り先(「Claude(Anthropic のクラウド)」か「この PC で動いているアプリ」)を出し、接続のたびに出る
- アクセストークンは 1 時間、リフレッシュトークンは 90 日。リフレッシュトークンは使うたびに入れ替わる
- MCP から作ったタスクとコメントも、画面からの操作と同じく通知・ルール・エージェントへのメンションが動く。メンションで run が立つのは、`mcp` にも server と同じ `ANTHROPIC_FEDERATION_RULE_ID`・`ANTHROPIC_ORGANIZATION_ID` を渡したときだけ(渡さなければ、エージェントが有効な環境でも MCP からのメンションは run を立てない)

### 構成と環境変数

`mcp` には下の表のものだけを渡す。`SECRET_ENCRYPTION_KEY`・`AUTH_*`・`STORAGE_*` と、`ANTHROPIC_*` のうちルール ID と組織 ID のほか(トークンのファイル・サービスアカウント・ワークスペース)は読まないので渡さない(GitHub App の秘密も読まない)。

| 名前 | 必須 | 例 |
| --- | --- | --- |
| `MCP_URL` | はい | `https://mcp-relaydesk.example.com`(`mcp` の公開 URL。末尾の `/` は除く) |
| `PUBLIC_URL` | はい | `https://relaydesk.example.com`(画面の公開 URL。承認画面へ送る先) |
| `DATABASE_URL` | いいえ | ロール `relaydesk_mcp` で繋ぐ URL(下の「DB のロール」)。既定値はローカルの所有者のロールなので、`mcp` は起動しない |
| `EVENT_BUS_URL` | いいえ | server と同じ NATS。MCP から書いた変更を画面へ知らせる合図を運ぶ。繋がらなければ起動しない |
| `PORT` | いいえ | `8090` |
| `GITHUB_WEB_URL` | いいえ | `https://github.com`(紐づいたプルリクエストのリポジトリの名前を PR の URL から出すのに使う。GitHub Enterprise のときだけ設定する) |
| `ANTHROPIC_FEDERATION_RULE_ID` | エージェントが有効なら | server と同じ値(秘密ではない)。組織 ID と揃うと、MCP からのメンションで run を立てる |
| `ANTHROPIC_ORGANIZATION_ID` | エージェントが有効なら | server と同じ値(秘密ではない) |

- `MCP_URL` と `PUBLIC_URL` は scheme と host のある絶対 URL にする。どちらかが無い、または絶対 URL でなければ起動に失敗する
- `ANTHROPIC_FEDERATION_RULE_ID`・`ANTHROPIC_ORGANIZATION_ID` は server と同じに確かめる(片方だけ、ルール ID が `fdrl_` で始まらないと起動に失敗する)
- server にも `mcp` と同じ `MCP_URL` を渡す(server でも、渡すなら絶対 URL にする。でなければ起動に失敗する)。渡すと承認画面(`/oauth/consent`)と接続中のアプリ(`/connections`)、それらの API が有効になり、接続中のアプリの画面に Claude に登録する URL(`<MCP_URL>/mcp`)が出る。渡さなければこれらの API は 404 で、画面にも出ない。利用者の無効化は `MCP_URL` に関係なく使える
- `/mcp` はセッションを持たないので、`mcp` は複数台にしてもセッションの固定が要らない
- `/mcp` は、1 つの `mcp` プロセスが同時に処理する要求を 6 本まで、利用者 1 人あたり 3 本までに絞る。超えた要求は待たせず `429`(`Retry-After: 1`)で断る。JSON-RPC のバッチ(JSON 配列の本文)は `400` で断る
- `/mcp` の本文は 1.25 MiB までで、超えると `413`、値(配列の要素やオブジェクトの欄)の数が 5,000 を超えると `400` で断る。64 KiB を超える本文の要求は、上の枠に加えて全体で 2 本・1 人 1 本までに絞り、超えると `429` で断る
- `/mcp` の要求は、応答を書き終えるまで 60 秒で打ち切る(応答を読まないクライアントや、止まった処理に枠を握らせない)
- `mcp` の DB の接続は 1 プロセスあたり最大 7 本(同時に処理する要求の上限 + 認証の分の 1 本)。CNPG の managed roles では `relaydesk_mcp` に `connectionLimit` を付け、`7 × mcp の Pod の数` 以上にする(ほかのロールの接続を `relaydesk_mcp` が使い切らないようにする)

### DB のロール

`mcp` は所有者でないロール `relaydesk_mcp` で繋ぎ、表の作成とデータの移行を流さない。

1. DB にロール `relaydesk_mcp`(LOGIN)を作る(例: `CREATE ROLE relaydesk_mcp LOGIN PASSWORD '...'`。CNPG なら managed roles)。権限は手で付けない
2. 所有者のロールで動くモード(server・worker・agent)が起動すると、移行の後に `relaydesk_mcp` の権限を揃える。付与するのは、道具と OAuth の口が使う表の、使う操作だけ。秘密を持つ表(GitHub の App など)と `users` への書き込みは付与しない。付与は起動のときだけ流れるので、すでに動いているなら起動し直す
3. そのあとで `mcp` を起動する。版を上げるときも、server を先に新しい版で起動してから `mcp` を起動する(新しい版で使う表の付与は、新しい版の移行が流す)

- ロールが無ければ付与を飛ばし、ログ(`skip db grants: role not found`)に残す。server・worker・agent はそのまま起動する
- PostgreSQL 15 以降では、付与より先に `mcp` が起動しても落ちない。付与が流れるまでは、DB を使う口(道具・登録・認可・トークン)が権限のエラーになる。PostgreSQL は権限を実行のたびに確かめるので、付与が流れれば `mcp` を起動し直さなくても通る
- PostgreSQL 14 以前では、付与の前のロールは PUBLIC から `public` の CREATE を継ぐので、付与より先に `mcp` を起動すると起動に失敗する(下の項目)。付与が流れてから `mcp` を起動し直す
- `mcp` は、繋いだロールが `public` スキーマの CREATE を持つ(所有者のロールで繋いだときなど)と起動しない。移行は `relaydesk_mcp` と PUBLIC から CREATE を外すが、`public` の持ち主が移行のロールでないなどで外せないときは、流す SQL を警告のログに出すだけで、server・worker・agent は起動する。そのときは `public` の持ち主のロールでその SQL を流す
- ローカルでは `docker/postgres-init.sh` が `relaydesk_mcp`(パスワードも `relaydesk_mcp`)を作り、`mise run mcp` がそのロールで繋ぐ。それより前に作ったボリュームでは、一度だけ手で作ってから server を起動し直す

```bash
docker exec relaydesk-postgres psql -U relaydesk -d relaydesk -c "CREATE ROLE relaydesk_mcp LOGIN PASSWORD 'relaydesk_mcp'"
```

#### `mcp` が侵されたと疑うとき

`relaydesk_mcp` の付与は道具と OAuth の口に要る分に絞ってあるが、`mcp` の Pod(と DB のパスワード)を握られると、次のことはできる。

- すでに接続を持つ利用者に、任意の期限のアクセストークンとリフレッシュトークンを作る(`oauth_tokens` の INSERT と `oauth_connections` の SELECT)。Pod を直した後も、そのトークンで外から使える。接続の無い利用者の接続は作れない(`oauth_connections`・`oauth_codes` に INSERT が無い)
- 付与のある表を、利用者の権限と関係なく読み書きする。全ワークスペースのタスク・コメント・利用者(メールアドレスを含む)を読み、タスクのタイトルや本文を書き換え、どの利用者としてでもコメントを足す
- `agent_runs` の表全体の INSERT・UPDATE と、`agent_run_inputs`・`agent_run_tool_results` の INSERT で、どの利用者としてでもエージェントに依頼を入れ、進行中の run の状態を書き換える。run が使う GitHub の installation は作業リポジトリの行から引いて照合するので、ほかのワークスペースの GitHub には届かない
- `outbox` の INSERT で、worker のルールに偽の出来事を入れる(ルールの動作はデータの書き換えだけ)

秘密を持つ表(GitHub の App など)は付与しておらず、`users` は SELECT だけなので、App の秘密を読むことと、利用者を書き換えることはできない。

疑ったら、次の順に対処する。

1. `mcp` を止める(Deployment の replicas を 0 にする)
2. `relaydesk_mcp` のパスワードを替える(CNPG なら managed roles のパスワードの Secret を替える。手で作ったなら `ALTER ROLE relaydesk_mcp PASSWORD '...'`)。残っている DB の接続は、スーパーユーザーか `pg_signal_backend` を持つロールで切る

   ```sql
   SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = 'relaydesk_mcp';
   ```

3. 所有者のロールで、全員の OAuth の接続を切る。トークン・コード・申請も消え、利用者はつなぎ直す。特定の利用者だけを止めるなら、システム管理者がその利用者を無効にする(MCP の接続もすべて切れる。下の「切断と無効化」)

   ```sql
   BEGIN;
   DELETE FROM oauth_tokens;
   DELETE FROM oauth_codes;
   DELETE FROM oauth_requests;
   DELETE FROM oauth_connections;
   COMMIT;
   ```

4. 終わっていない run を確かめ、覚えの無いものは、タスクのタイムラインの run のカードから中止する。終わっていない run は次で一覧できる

   ```sql
   SELECT id, workspace_id, task_id, requester_id, state, created_at FROM agent_runs
   WHERE state IN ('queued', 'running', 'waiting_ci', 'waiting_reply') ORDER BY created_at;
   ```

5. 原因を除いてから、新しいパスワードで `mcp` を起動し直す

### ローカルで動かす

`mcp` も DB と NATS を使うので、先に `mise run up` で依存を起動しておく。

```bash
mise run server   # MCP_URL=http://localhost:8091 は mise.toml にある
mise run web      # 承認画面は http://localhost:8080/oauth/consent
mise run mcp      # MCP と OAuth の口を起動する(:8091。PUBLIC_URL=http://localhost:8080)
```

Claude Code からは `claude mcp add --transport http relaydesk http://localhost:8091/mcp` で繋ぐ。web は MCP と OAuth の口を proxy しない(クライアントは :8091 に直に繋ぐ)。Claude のアプリ(Web など)は Anthropic のサーバから繋ぐので、localhost には届かない。

### 公開する

- `mcp` は画面と別の名前(例: `mcp-relaydesk.example.com`)で公開する。ワイルドカードの証明書(`*.example.com`)を使うなら、証明書が覆うのは 1 段の名前だけなので、`mcp.relaydesk.example.com` のような 2 段の名前にしない
- Cloudflare Access などで画面を守るときは、`mcp` の名前を丸ごと Bypass にし、画面の名前は守ったままにする。Claude のアプリは Anthropic のサーバから、ローカルのエージェントはブラウザを通さずに `mcp` へ繋ぐので、Access のログインを通れない。承認画面は画面の名前にあるので、Access と relaydesk のログインの後ろに残る
- WAF や Bot の規則が Anthropic からの通信を止める(403・429)と、Claude に「Couldn't reach」と出る。そのときは `mcp` の名前を規則の対象から外す

### 接続する

**Claude(Web・Desktop・スマホ)**

Web の Claude の設定のコネクタで、カスタムコネクタを足し、URL に `<MCP_URL>/mcp` を入れる。この URL は relaydesk の「接続中のアプリ」(`/connections`)にも出ていて、コピーできる。コネクタを接続すると relaydesk の承認画面が開くので、ログインして「許可する」を押す。Desktop とスマホのアプリは、Web で足したコネクタをそのまま使う。

**Claude Code**

```sh
claude mcp add --transport http relaydesk <MCP_URL>/mcp
```

追加したら Claude Code の中で `/mcp` を開き、relaydesk を選んで認証する。ブラウザが開くので、relaydesk にログインして承認画面(`/oauth/consent`)で「許可する」を押す。

**Codex**

`~/.codex/config.toml` に書く。

```toml
[mcp_servers.relaydesk]
url = "<MCP_URL>/mcp"
```

そのうえでログインする。

```sh
codex mcp login relaydesk
```

書き方とコマンドは各ツールのバージョンで変わりうる。詳しくは各ツールの公式ドキュメントを見る。

### 動くことを確かめる

1. 上の手順で接続し、承認する
2. Claude か Claude Code に「relaydesk の自分のタスクを一覧して」と頼む。`list_workspaces` で自分のワークスペースの ID を引いたあと `list_my_tasks` が呼ばれ、自分が担当しているタスクが返れば成功
3. アカウントのメニューの「接続中のアプリ」(`/connections`)に、いま接続したアプリが出ていることを確かめる

### 道具

結果は、自分が見られるプロジェクトのものだけ。`workspaceId` は `list_workspaces` で得た ID を使う。

| 道具 | 内容 | 主な入力 |
| --- | --- | --- |
| `list_workspaces` | 参加しているワークスペースの一覧 | なし |
| `list_projects` | ワークスペースの中で見られるプロジェクトの一覧 | `workspaceId` |
| `list_milestones` | プロジェクトのマイルストーンの一覧(ID と名前。期限の昇順) | `workspaceId`、`projectId` |
| `list_my_tasks` | 自分か自分のチームが担当しているタスクの一覧(完了・中止も含む。本文・コメント・関連は含まない。件数とバイト数で区切り、続きは `nextCursor` を `cursor` に渡して読む) | `workspaceId`(任意: `cursor`) |
| `list_tasks` | ステータス・担当者・ラベル・期限(範囲か期限なし)で絞ったタスクの一覧(子タスクを含む。本文は含まない。1 回に 100 件まで。大きいと少なくなり、続きは `nextCursor` を `cursor` に渡して読む) | `workspaceId`(任意: `cursor` と条件の `statusIds`・`assignees`・`labelIds`・`dueFrom`・`dueTo`・`noDue`) |
| `search_tasks` | タイトル・本文・コメントをキーワードの部分一致で検索 | `workspaceId`、`query` |
| `get_task` | キー(例: `ABC-123`)でタスクを読む。本文・コメント・関連・紐づいたプルリクエストを返す。関連の相手と親はキーも返す(関連の相手が 50 件を超えると、51 件目からは ID だけ) | `workspaceId`、`key` |
| `get_workspace_catalog` | ステータス・ラベルと、担当者にできるメンバー(人とエージェント。閲覧者とサービスアカウントは含まない)の一覧 | `workspaceId` |
| `create_task` | プロジェクトにタスクを作る | `workspaceId`、`projectId`、`title`(任意: `body`・`statusId`・`assignees`・`dueDate`・`labelIds`・`milestoneId`) |
| `update_task` | タイトル・本文・ステータス・担当者・期限・ラベル・マイルストーン・親のタスクを変える。省略した項目は変えない | `workspaceId`、`key`(任意: 変える項目) |
| `add_comment` | 自分としてコメントを書く | `workspaceId`、`key`、`body` |

- `projectId`・`statusId`・ラベルや担当者の ID は、`list_projects` と `get_workspace_catalog` で得る。プロジェクトのキーではなく ID を使う
- `assignees` は `kind`(`user`・`agent`・`team`)と `id` の組。`team` の ID を得る道具は無いので、既存のタスクの担当にあるチームを残すときだけ指定する
- `update_task` の `assignees`・`labelIds` は指定すると丸ごと置き換える。空の配列で全部外す。`dueDate`(`YYYY-MM-DD`)は空文字で外す
- `milestoneId` は、タスクと同じプロジェクトの `list_milestones` で得る。`update_task` では空文字で外す
- 既存のタスクを子タスクにするときは、`update_task` で子の側を `key` で指し、`parentKey` に親のキー(同じプロジェクトの、親を持たないタスク)を渡す。空文字で親から外す
- 重複扱いのステータス(`get_workspace_catalog` の `duplicate` が true)は、`create_task`・`update_task` のどちらの `statusId` にも指定できない

### 切断と無効化

- 利用者本人は、アカウントのメニューの「接続中のアプリ」(`/connections`)で、アプリごとに切断できる。切断するとそのアプリのトークンは使えなくなる
- システム管理者が利用者を無効にすると、その利用者は全 API が 403 になり、MCP の接続もすべて切れる(server に `MCP_URL` が無くても切れる)。すでに開いている通知の接続(SSE)は、長くても 15 分で切れる

## 環境変数

| 名前 | 必須 | 既定値 / 例 |
| --- | --- | --- |
| `PORT` | いいえ | `8090` |
| `DATABASE_URL` | いいえ | `postgres://relaydesk:relaydesk@localhost:5432/relaydesk?sslmode=disable` |
| `DATABASE_MAX_OPEN_CONNS` | いいえ | `7`(server・worker・agent が 1 プロセスで開く DB の接続の上限。4〜100。「DB の接続の上限」の節) |
| `EVENT_BUS_URL` | いいえ | `nats://localhost:4222`(イベントを運ぶ NATS。server・worker・agent・mcp が使う。worker には JetStream が要る) |
| `EVENT_BUS_STREAM_REPLICAS` | いいえ | `1`(worker が作る出来事の stream を写す nats-server の数。1〜5。NATS がクラスタなら台数にする) |
| `STORAGE_ENDPOINT` | いいえ | `http://localhost:3900`(添付を置く S3 互換のオブジェクトストレージ。server が読み書きに使う。worker・agent は添付を読み書きしないので、`STORAGE_*` は渡さず既定値のままでよい) |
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
| `MCP_URL` | mcp では必須 | `https://mcp-relaydesk.example.com`(`mcp` の公開 URL。使うのは server(承認画面と接続中のアプリを有効にする)と mcp(OAuth の発行者)。どのモードも、渡されていれば絶対 URL かを確かめ、そうでなければ起動に失敗する) |

`AUTH_*` は `mise run up` が repo ルートの `.env.idp` に書き出し、mise が読み込む。

`ANTHROPIC_*` は「エージェント」の表にある。`mcp` が読むのはそのうち `ANTHROPIC_FEDERATION_RULE_ID`・`ANTHROPIC_ORGANIZATION_ID` だけで、ほかに読むものは「MCP」の「構成と環境変数」にある。
