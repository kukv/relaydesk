import { GitMerge, GitPullRequest, GitPullRequestClosed, GitPullRequestDraft, type LucideIcon } from "lucide-react";
import type { components } from "../../api/schema.gen";
import { cx } from "../../ui/cx";

export type PullRequestCounts = components["schemas"]["PullRequestCounts"];
export type PullRequestState = components["schemas"]["PullRequestState"];

// PR の状態の名前・色・アイコン(一覧の印と詳細の行で同じにする)。
// 色はデザインシステムのトークンから選ぶ。紫のトークンが無いので、マージ済みは藍(accent-hover)にする
export const pullRequestStates: Record<PullRequestState, { label: string; className: string; Icon: LucideIcon }> = {
  open: { label: "オープン", className: "text-success-ink", Icon: GitPullRequest },
  draft: { label: "ドラフト", className: "text-ink-sub", Icon: GitPullRequestDraft },
  merged: { label: "マージ済み", className: "text-accent-hover", Icon: GitMerge },
  closed: { label: "クローズ", className: "text-danger-ink", Icon: GitPullRequestClosed },
};

/** 一覧の印の色にする状態。オープン → ドラフト → マージ済み → クローズ の順に、あるものを選ぶ。0 件なら null。 */
export function pullRequestTone(c: PullRequestCounts): PullRequestState | null {
  if (c.open > 0) return "open";
  if (c.draft > 0) return "draft";
  if (c.merged > 0) return "merged";
  if (c.closed > 0) return "closed";
  return null;
}

// 一覧・ボードの行の PR の印: アイコンと数(すべての状態の合計)。数が 0 なら出さない
export function PullRequestBadge({ counts }: { counts: PullRequestCounts }) {
  const tone = pullRequestTone(counts);
  if (tone === null) return null;
  const { label, className, Icon } = pullRequestStates[tone];
  return (
    <span className={cx("flex shrink-0 items-center gap-0.5 text-2xs font-medium tabular-nums", className)}>
      <Icon aria-hidden="true" className="size-3" strokeWidth={2} />
      {/* 読み上げでは、色で示す状態も名前で出す */}
      <span className="sr-only">プルリクエスト({label}) </span>
      {counts.open + counts.draft + counts.merged + counts.closed}
    </span>
  );
}
