---
paths:
  - "web/src/ui/**"
  - "web/src/theme/**"
  - "web/**/*.stories.tsx"
---

# Web UI

部品層 `web/src/ui/`、デザイントークン、Storybook の規約。見た目の決まりはデザインシステムの設計書に従う。

## Rule

### 部品層

- 部品は `web/src/ui/` の自前層に置く。土台は Radix UI + Tailwind CSS v4 + `lucide-react`。
- Radix は `ui/` の中でだけ import する。画面が必要とする振る舞いが無ければ、画面で Radix を使わず `ui/` に部品を足す。
- 部品は見た目と操作だけを持つ。`useApp` や TanStack Query などのデータ取得に依存させず、値とコールバックを props で受ける。
- クラス名の結合は `cx`(`ui/cx.ts`)を使う。
- シェルは広い画面ではサイドメニュー(`Sidebar`)、スマホ(840px 未満)では上部の帯(`TopBar`。ワークスペースの切り替えとアカウントのメニュー)と下部メニュー(`BottomNav`)にする。振る舞いを変えるときは `useIsNarrow()` を使い、見た目だけの違いは Tailwind の `min-[840px]:` で書く。

### デザイントークン

- 色・角丸・フォントのトークンは `web/src/theme/index.css` の `@theme` に定義し、トークン名のクラスで使う。ダークは `[data-theme="dark"]` の CSS 変数の上書きで持つ。部品や画面に色コードを直書きしない。
- 例外はワークスペースのデータの色(ステータス・ラベル・プロジェクト・選択肢)。`style={{ backgroundColor: c }}` で点・印にだけ使い、文字色にしない。
- トークンを足す・変えるときは `index.css` だけを書き換え、`theme/Tokens.stories.tsx` で一覧を確かめる。
- フォントは `@fontsource-variable/*` を同梱する。Google Fonts や CDN から読まない。
- スマホのタップ対象は 44px 以上。文字のコントラストは 4.5:1 以上。アイコンだけのボタンには `aria-label` を付ける。

### Storybook

- 部品と画面はファイルの隣に `*.stories.tsx` を置き、見た目の確認とレビューに使う。`title` は `ui/<部品名>` / `features/<画面名>` / `app/<名前>`(`web/src/app/` のシェルの部品)。
- 部品の Story は状態を並べる(種類 × 通常 / 無効 / 読み込み中 等)。
- 画面の Story は `testing/StoryProviders.tsx` の偽の `Api` で描き、少なくとも「通常」「空」「読み込み失敗」を置く。読み込み中・失敗とサンプルデータは `testing/fakeApi.ts`・`testing/samples.ts` を使う。MSW は入れない。
- `@storybook/addon-a11y` の検査結果を見て、違反を残さない。
- CI は `npm run build-storybook` を流すので、Story が壊れたまま push しない。

## Why

- 部品を 1 層に集めると、見た目の変更が部品とトークンの書き換えで済み、画面ごとの見た目のぶれが無くなる。
- 色をトークン経由にすると、配色とダークの切り替えが `index.css` の 1 か所で終わる。
- Story があれば、ユーザが画面を目で見てレビューでき、状態ごとの崩れにも気づける。

## How to apply

✅ `<Button variant="primary" loading={pending}>` / `className={cx("flex items-center gap-2", active && "font-semibold")}` / `<span style={{ backgroundColor: status.color }} />`
❌ 画面で `@radix-ui/react-dialog` を直接 import する / `style={{ color: "#2563EB" }}` / 部品の中で `useQuery` を呼ぶ。

## 関連

- rule: [web-architecture](web-architecture.md) / [testing](testing.md)
