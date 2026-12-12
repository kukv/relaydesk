import type { Meta, StoryObj } from "@storybook/react-vite";

// 色の名前とクラス。値は index.css が正(ここには書かない)
const colors = [
  ["ground", "地", "bg-ground"],
  ["surface", "面", "bg-surface"],
  ["side", "サイド", "bg-side"],
  ["side-selected", "サイドの選択", "bg-side-selected"],
  ["ink", "文字", "bg-ink"],
  ["ink-sub", "補助", "bg-ink-sub"],
  ["line", "線", "bg-line"],
  ["line-soft", "行の区切り", "bg-line-soft"],
  ["accent", "アクセント", "bg-accent"],
  ["accent-hover", "アクセントのホバー", "bg-accent-hover"],
  ["accent-soft", "選択の地", "bg-accent-soft"],
  ["danger", "危険", "bg-danger"],
  ["danger-ink", "危険の字", "bg-danger-ink"],
  ["warning", "警告", "bg-warning"],
  ["warning-ink", "警告の字", "bg-warning-ink"],
  ["success", "成功", "bg-success"],
  ["success-ink", "成功の字", "bg-success-ink"],
  ["inverse-accent", "反転した地の操作", "bg-inverse-accent"],
  ["scrim", "ダイアログの幕", "bg-scrim"],
  ["highlight", "検索の一致の地", "bg-highlight"],
] as const;

const texts = [
  ["text-2xl font-semibold", "24 / 600", "ページの見出し"],
  ["text-lg font-semibold", "18 / 600", "画面の見出し タスク管理ツール"],
  ["text-base font-semibold", "16 / 600", "節の見出し・タスク詳細のタイトル"],
  ["text-sm", "14 / 400", "本文の長文(タスクの説明・コメント)"],
  ["text-ui", "13 / 400", "本文の基準。表・メニュー・ボタン"],
  ["text-xs text-ink-sub", "12 / 400", "表の見出し・補助情報・チップ"],
  ["text-2xs font-semibold text-ink-sub", "11 / 600", "区分のラベル・バッジ"],
] as const;

const radii = [
  ["rounded-chip", "4 チップ"],
  ["rounded-control", "6 部品"],
  ["rounded-card", "8 カード"],
] as const;

function Panel({ theme }: { theme: "light" | "dark" }) {
  return (
    // 文字色は body で解決済みの値を継承するので、包む要素でも地と文字を当て直す
    <div data-theme={theme} className="flex flex-col gap-5 rounded-card border border-line bg-ground p-4 text-ink">
      <h2 className="m-0 text-2xs font-semibold text-ink-sub">{theme === "light" ? "ライト" : "ダーク"}</h2>
      <div className="grid grid-cols-[repeat(auto-fill,minmax(104px,1fr))] gap-2.5">
        {colors.map(([name, label, cls]) => (
          <div key={name} className="flex flex-col gap-1 text-2xs">
            <span className={`h-11 rounded-control border border-line ${cls}`} />
            <b>{label}</b>
            <code className="text-ink-sub">{name}</code>
          </div>
        ))}
      </div>
      <div className="flex flex-wrap items-center gap-2 rounded-control border border-line bg-surface px-2.5 py-2">
        <span className="tabular-nums text-ink-sub">TM-42</span>
        <span className="font-medium">ワークスペースごとのカスタムプロパティ</span>
        <a href="#tokens" className="text-accent-hover">リンク</a>
        <span className="text-danger-ink">エラーの文</span>
        <span className="text-warning-ink">警告の文</span>
        <span className="text-success-ink">成功の文</span>
        <span className="ml-auto rounded-control bg-accent px-2.5 py-1 text-xs font-semibold text-on-accent">新規タスク</span>
      </div>
      <div className="flex flex-col gap-1.5 rounded-control border border-line-soft bg-surface p-3">
        {texts.map(([cls, size, sample]) => (
          <div key={size} className="flex items-baseline gap-3">
            <span className="w-16 shrink-0 text-2xs font-semibold text-ink-sub tabular-nums">{size}</span>
            <span className={cls}>{sample}</span>
          </div>
        ))}
        <span className="text-sm tabular-nums">TM-128 · 12/20 · 1,280 pt · 2026/03/31</span>
      </div>
      <div className="flex items-end gap-3">
        {radii.map(([cls, label]) => (
          <div key={cls} className="flex flex-col gap-1 text-2xs">
            <span className={`h-10 w-14 border border-line bg-surface ${cls}`} />
            {label}
          </div>
        ))}
        <div className="flex flex-col gap-1 text-2xs">
          <span className="h-10 w-16 rounded-control border border-line bg-surface shadow-menu" />
          メニューの影
        </div>
        <div className="flex flex-col gap-1 text-2xs">
          <span className="h-10 w-16 rounded-control border border-line bg-surface shadow-overlay" />
          ダイアログの影
        </div>
      </div>
    </div>
  );
}

const meta: Meta = { title: "theme/Tokens" };
export default meta;

// ライトとダークを並べる。ツールバーのテーマに左右されないようライトに固定する
export const LightAndDark: StoryObj = {
  globals: { theme: "light" },
  render: () => (
    <div className="grid grid-cols-[repeat(auto-fit,minmax(min(520px,100%),1fr))] gap-4 p-6">
      <Panel theme="light" />
      <Panel theme="dark" />
    </div>
  ),
};
