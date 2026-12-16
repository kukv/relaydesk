import { useState } from "react";
import { Avatar } from "../../ui/Avatar";
import { Button } from "../../ui/Button";
import { cx } from "../../ui/cx";
import { Dialog } from "../../ui/Dialog";
import { dateTimeText } from "../tasks/dates";
import { awaitsApproval, endReasonMessage, isActiveRun, manText, originText, reviewCountText, runStateLabel } from "./agentRunText";
import { useCancelAgentRun, type AgentRun } from "./useAgentRuns";

// タイムラインに出るエージェントの 1 回の実行(デザイン §8.5 の吹き出しと同じ枠の札)。
// 状態・使用量・ツールの要約を出し、実行中・待機なら中止できる

const recentSteps = 5;

const stateTone: Record<AgentRun["state"], string> = {
  queued: "border-line text-ink-sub",
  running: "border-accent/30 bg-accent-soft text-accent-hover",
  waiting_ci: "border-accent/30 bg-accent-soft text-accent-hover",
  waiting_reply: "border-accent/30 bg-accent-soft text-accent-hover",
  completed: "border-line text-success-ink",
  failed: "border-line text-danger-ink",
  canceled: "border-line text-ink-sub",
};

type Props = {
  workspaceId: string;
  taskId: string;
  run: AgentRun;
  // 依頼した人の表示名
  requesterName: string;
  // 中止できる(owner・participant)
  canEdit: boolean;
  // 確認待ちの質問(提案を含む)の吹き出しへ移る。質問のコメントが今のタイムラインに出ているときだけ渡す
  onShowQuestion?: () => void;
};

export function AgentRunCard({ workspaceId, taskId, run, requesterName, canEdit, onShowQuestion }: Props) {
  const cancel = useCancelAgentRun(workspaceId, taskId);
  const [confirming, setConfirming] = useState(false);
  const [showAll, setShowAll] = useState(false);
  const agentName = run.agent?.displayName ?? "削除されたエージェント";
  const reason = endReasonMessage(run);
  const active = isActiveRun(run);
  const origin = originText(run);
  const start = showAll ? 0 : Math.max(0, run.steps.length - recentSteps);

  return (
    <article aria-label={`${agentName} の実行`} className="flex gap-2.5">
      <Avatar kind="agent" name={agentName} size="lg" />
      <div className="flex min-w-0 flex-1 flex-col gap-2 rounded-card border border-line bg-surface px-3 py-2.5">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
          <span className="text-ui font-semibold">{agentName}</span>
          <span className="text-xs text-ink-sub">{requesterName} の依頼</span>
          <span
            className={cx("inline-flex h-[18px] items-center rounded-chip border px-1.5 text-2xs font-semibold", stateTone[run.state])}
          >
            {runStateLabel(run)}
          </span>
          {origin !== null && (
            <span className="inline-flex h-[18px] items-center rounded-chip border border-line px-1.5 text-2xs font-semibold text-ink-sub">
              {origin}
            </span>
          )}
          <span className="ml-auto shrink-0 text-xs tabular-nums text-ink-sub">{dateTimeText(run.createdAt)}</span>
        </div>
        {reason !== null && <p className="m-0 text-xs text-ink-sub">{reason}</p>}
        {run.review !== undefined && <p className="m-0 text-xs text-ink-sub">{reviewCountText(run.review)}</p>}
        <p className="m-0 text-xs tabular-nums text-ink-sub">
          {`${manText(run.usage.weighted)} / ${manText(run.tokenLimit)} トークン`}
        </p>
        {run.steps.length > 0 && (
          <div className="flex flex-col gap-1">
            <ul aria-label="ツールの実行" className="m-0 flex list-none flex-col gap-0.5 p-0">
              {run.steps.slice(start).map((s, i) => (
                <li
                  key={start + i}
                  className={cx("flex gap-2 text-xs", s.isError ? "text-warning-ink" : "text-ink-sub")}
                >
                  <span className="shrink-0 font-semibold">{s.tool}</span>
                  <span className="min-w-0 break-words">{s.summary}</span>
                </li>
              ))}
            </ul>
            {run.steps.length > recentSteps && (
              <div>
                <Button variant="ghost" size="sm" onClick={() => setShowAll((v) => !v)}>
                  {showAll ? "新しい 5 件だけ表示" : "すべて表示"}
                </Button>
              </div>
            )}
          </div>
        )}
        {((run.state === "waiting_reply" && onShowQuestion !== undefined) || (active && canEdit)) && (
          <div className="flex flex-wrap gap-2">
            {run.state === "waiting_reply" && onShowQuestion !== undefined && (
              <Button variant="secondary" size="sm" onClick={onShowQuestion}>
                {awaitsApproval(run) ? "提案を見る" : "質問を見る"}
              </Button>
            )}
            {active && canEdit && (
              <Button variant="secondary" size="sm" onClick={() => setConfirming(true)}>
                中止
              </Button>
            )}
          </div>
        )}
      </div>
      <Dialog
        open={confirming}
        onOpenChange={setConfirming}
        title="run を中止しますか"
        footer={
          <>
            <Button variant="secondary" onClick={() => setConfirming(false)}>
              戻る
            </Button>
            <Button
              variant="danger"
              loading={cancel.isPending}
              onClick={() => cancel.mutate(run.id, { onSettled: () => setConfirming(false) })}
            >
              中止する
            </Button>
          </>
        }
      >
        <p className="m-0">{agentName} の実行を中止します。ここまでの結果は残ります</p>
      </Dialog>
    </article>
  );
}
