---
paths:
  - "web/src/**/*.{ts,tsx}"
---

# Web Architecture

`web/`(React + Vite + TypeScript)のディレクトリ構成、サーバ状態の扱い、依存の注入。

## Rule

### ディレクトリ

- `features/<ctx>/`: 画面(`*Page.tsx`・`*Dialog.tsx`・`*Tab.tsx`・`*Section.tsx`)と、その画面のデータ取得 hooks(`useTasks.ts` 等)・純粋な補助関数(`view.ts`・`gantt.ts` 等)。ctx は `session` / `workspace` / `tasks` / `task` / `project` / `inbox` / `mytasks` / `search` / `settings` / `rules`。一緒に変わるものを一緒に置く。
- `app/`: 画面をまたぐもの。シェル(`Shell.tsx`・`Sidebar.tsx`・`TopBar.tsx`・`BottomNav.tsx`・`AccountMenu.tsx`)、ルーティング(`router.tsx`、TanStack Router)、認証(`auth.ts`、oidc-client-ts)、SSE(`workspaceEvents.ts` / `useWorkspaceEvents.ts`)、通知(`notice.ts` / `NoticeHost.tsx`)、ショートカット(`shortcuts.ts`)、依存の注入(`AppProviders.tsx`)。
- `api/`: 生成型 `schema.gen.ts`(手で直さない。`server-http-api.md`)と、openapi-fetch のクライアント `client.ts`(`createApi`・`ApiError`)。
- `ui/`・`theme/`: 部品とデザイントークン(`web-ui.md`)。`testing/`: テストと Story で共有する偽の `Api`(`fakeApi.ts`)とサンプルデータ(`samples.ts`)。

### サーバ状態は TanStack Query

- サーバのデータは `useQuery` で取り、コンポーネントの state に写して持たない。複数の画面で使う取得・更新は `features/<ctx>/` の hook にまとめる。1 つの画面やダイアログでしか使わない呼び出しは、その中で `useQuery` / `useMutation` や async 関数から `api` を直接呼んでよい。
- ワークスペースに属するクエリのキーは `[リソース名, workspaceId, ...]` の形にし、**2 番目を必ず `workspaceId` にする**(`useWorkspaceEvents` の再接続時の一括無効化がこれに依存する)。ワークスペースに属さないクエリのキーには `workspaceId` を入れない(例: `["session"]`、`["workspaces"]`、`["my-invitations"]`、`["system-admins"]`)。
- 更新が成功したら、影響するクエリを無効化する(`useMutation` の `onSuccess` か、async 関数の中で `queryClient.invalidateQueries`)。SSE が遅れても自分の画面はすぐ更新される。
- 他の人の変更は SSE のイベントで無効化する。イベントとクエリキーの対応は `app/useWorkspaceEvents.ts` に集め、新しいクエリを足したらここにも足す。再接続時は表示中のワークスペースのクエリをすべて無効化する。
- ワークスペースの設定(ステータス・ラベル・チーム・メンバー・プロパティ)の変更にはイベントが無い。設定のクエリは画面を開いたときと自分の更新の後に取り直す。

### ドメインロジックを TS に複製しない

- 見られるか・権限・通知の宛先・検索の一致はサーバが決める。web は返された値での絞り込み・並べ替え・グループ分けと表示文言への変換だけを行う。
- 権限の足りない操作は隠すだけにする(本人のロールは `members` の `role` と `Project.myRole` から)。判定の正本はサーバで、403 が返れば `showNotice` で伝える。
- 例外は入力欄の即時チェック。ボタンの活性などの使い勝手のためで、判定の正本はサーバの検証。

### 依存の注入とエラー

- `api`(`Api`)・`auth`・`events` は `AppProviders` で渡し、コンポーネントと hook は `useApp()` で受け取る。モジュールのトップレベルで生成したものを直接 import しない。
- テストと Story は偽の `Api`(`fakeApi`)を渡して差し替える。`events` を省くと何も接続しない。
- API のエラーは `ApiError`(`status` と `code`)で届く。画面で個別に扱うのは意味のある場合だけ(例: 404 で「このタスクは見られなくなりました」を出す)。401 は `createApi` の `onUnauthorized` がまとめてウェルカム画面へ戻す。
- 画面遷移をまたいでも見せたいアプリ共通の通知は `app/notice.ts` の `showNotice` で出す。画面ごとに通知の仕組みを作らない。

### 画面は部品で組む

- 画面は `web/src/ui/` の部品を組み合わせて作り、画面固有のスタイルは配置(レイアウト)に限る。Radix UI を画面から直接 import しない(必要なら `ui/` に部品を足す)。アイコンの `lucide-react` は画面から直接使ってよい。
- 画面には Story(`*.stories.tsx`)を置く(`web-ui.md`)。

## Why

- サーバ状態をキャッシュ 1 か所に集め、無効化だけで取り直すと、どの画面も同じデータを見て食い違わない。キーの形を揃えるのは、ワークスペース単位の一括無効化を 1 行で書けるようにするため。
- ドメインロジックを TS に書き写すと、サーバと規則がずれる。判定はサーバの domain の 1 か所に置く。
- 依存を Context で渡すと、テストと Story がネットワーク無しで同じ画面を描ける。

## How to apply

✅ `const { api } = useApp();` を hook の中で使い、`useMutation({ ..., onSuccess: invalidate })` / `queryKey: ["tasks", workspaceId, projectId]`
❌ TS でタスクを見られるかを判定する / 画面ごとに `useState` で一覧を持って手で更新する / `queryKey: [workspaceId, "tasks"]` のように順を変える。

## 関連

- rule: [web-ui](web-ui.md) / [server-http-api](server-http-api.md) / [testing](testing.md)
