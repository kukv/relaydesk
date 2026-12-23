# relaydesk

セルフホスト型のタスク管理ツール。Go(Gin + GORM)のサーバと React の SPA を、`api/openapi.yaml` の API 契約(REST)で繋ぐ。本番は SPA を埋め込んだ Go の単一バイナリ(1 イメージ)。

## コミュニケーション言語

**ユーザとのやり取りは全て日本語で行う。** 応答・説明・質問・PR/commit メッセージ・コードコメントを含め、ユーザ向けの文章は日本語で書く(英語で返さない)。

## コマンド

`mise run <name>` で動かす。

- 依存の起動・停止: `up` / `down`
- サーバ: `server`(:8090)・`worker`・`agent`・`mcp`(:8091)、`test`、`lint`
- web(:8080。`/api` と `/config.json` を :8090 へ proxy): `web`、`web-test`、`web-lint`、`web-build`(出力先は `server/web/dist`)。Storybook は `web/` で `npm run storybook`
- E2E: `e2e`(専用の依存を別のポートで立てて Playwright を流す。先に `web/` と `e2e/` で `npm ci`、`e2e/` で `npx playwright install chromium`。`E2E_KEEP=1` で依存を残す。テストデータの足し方は `e2e/seed/make-seed.sh` の先頭)
- 生成コードの再生成(Go と TypeScript): `gen`

## 絶対に守る原則

詳細は `.claude/rules/*.md` に置かれ、編集対象に応じて自動ロードされる。ここでは絶対に外せない 4 原則だけ:

1. **層責務と依存方向**: http → app ← infra / domain は横断・逆方向の依存禁止
2. **「nil かつエラー無し」を返さない**: 単一値の検索で見つからないときは `domain.ErrNotFound` で表現する。公開 API で nil を「不在」の意味で返したい場合は、事前にユーザ承認を得る
3. **リッチドメイン**: ビジネスロジックは domain に。app のサービスは薄い orchestration。集約は object graph(子を ID で持たない)
4. **`api/openapi.yaml` が正本**: API を変えるときは先にこれを直して `mise run gen` で再生成する。生成物(`*.gen.*`)を手で直さない

## rules の書き方

`.claude/rules/*.md` には原則だけを書く。特定のメソッド・操作だけの例外や手順(誰が呼ぶか・ロックの取り方など)は、そのコードの doc コメントに書き、rules には足さない。
