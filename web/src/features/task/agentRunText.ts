import type { AgentRun } from "./useAgentRuns";

const stateLabel: Record<AgentRun["state"], string> = {
  queued: "待機中",
  running: "実行中",
  waiting_ci: "CI 待ち",
  waiting_reply: "確認待ち",
  completed: "完了",
  failed: "失敗",
  canceled: "中止",
};

/** 子タスクへの分割の提案の承認を待っているか。 */
export function awaitsApproval(run: Pick<AgentRun, "state" | "questions">): boolean {
  return run.state === "waiting_reply" && run.questions.some((q) => q.waiting && q.proposal !== undefined);
}

/** 状態のバッジの文言。返事を待っているものが提案なら「承認待ち」。 */
export function runStateLabel(run: Pick<AgentRun, "state" | "questions">): string {
  return awaitsApproval(run) ? "承認待ち" : stateLabel[run.state];
}

/** 終わっていない run(待機・実行中・CI 待ち・確認待ち)。エージェントの設定を変えられず、中止できる。 */
export function isActiveRun(run: Pick<AgentRun, "state">): boolean {
  return run.state === "queued" || run.state === "running" || run.state === "waiting_ci" || run.state === "waiting_reply";
}

type EndReason = NonNullable<AgentRun["endReason"]>;

// 失敗と中止のときに出す、終わった理由の短い文。正常に完了した理由(completed)は出さない
const endReasonText: Record<EndReason, string> = {
  completed: "",
  token_limit: "トークンの上限に達したため止まりました",
  time_limit: "実行時間の上限に達したため止まりました",
  api_key_invalid: "API キーが無効です",
  api_key_missing: "API キーが設定されていません",
  auth_failed: "Anthropic への認証に失敗しました",
  refusal: "モデルが応答を断りました",
  max_tokens: "1 回の応答の長さの上限に達したため止まりました",
  provider_error: "モデルの提供元でエラーが起きました",
  requester_lost_access: "依頼した人がこのタスクを編集できなくなったため止めました",
  canceled_by_user: "中止されました",
  agent_deleted: "エージェントが削除されたため止めました",
  task_unavailable: "タスクが移されたか、見られなくなったため止めました",
  budget_exhausted: "ワークスペースの今月のトークンの予算を使い切ったため止めました",
  sandbox_lost: "作業場所(サンドボックス)が 2 回消えたため止めました",
  internal_error: "relaydesk の内部のエラーで止めました",
  blocked: "前提のタスクが終わっていないため、着手しませんでした",
  review_unavailable: "レビューできる PR か、レビュー用の App が無いため、止めました",
};

/** 失敗・中止の理由の文。それ以外の状態(終わっていない・完了)は null。 */
export function endReasonMessage(run: AgentRun): string | null {
  if (run.state !== "failed" && run.state !== "canceled") return null;
  if (run.endReason === undefined) return null;
  return endReasonText[run.endReason] || null;
}

// run の最初の依頼の出どころの印。人のメンション(mention)には出さない
const originLabel: Record<AgentRun["origin"], string | null> = {
  mention: null,
  auto_review: "自動レビュー",
  review_findings: "レビューの指摘",
  automation: "自動修正",
};

/** run の出どころの印の文言。人のメンションなら null。 */
export function originText(run: Pick<AgentRun, "origin">): string | null {
  return originLabel[run.origin];
}

/** レビューを書いた run の指摘の件数の文。 */
export function reviewCountText(review: NonNullable<AgentRun["review"]>): string {
  return `直すべき ${review.mustFix} 件・任意 ${review.optional} 件`;
}

/** トークン数を万の単位にする(120000 → "12万"、125000 → "12.5万"、50000 → "5万")。 */
export function manText(tokens: number): string {
  const man = Math.round((tokens / 10000) * 10) / 10;
  return `${man.toLocaleString("ja-JP")}万`;
}
