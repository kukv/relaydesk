import { useId } from "react";
import { Button } from "../../ui/Button";
import { useCancelReviewFlow, type ReviewFlow } from "./useReviewFlows";

// タスクに出す自動レビューの流れの知らせ。待っている間(CI・レビュー・修正の順番)は、待っていることと「やめる」を出す。
// reviewing・fixing は run の札が出ているので出さない。終わった流れは、最新のものが run の終わり方から分からない理由
// (見る PR が残らなかった・次のエージェントが居なくなった)のときだけ、1 行出す。文はサーバーが流れの終わりに書くコメントに合わせる。

type Pull = ReviewFlow["pullRequests"][number];

const waitingText: Partial<Record<ReviewFlow["phase"], string>> = {
  waiting_ci: "CI が通ったらレビューします",
  waiting_review: "レビューの順番を待っています",
  waiting_fix: "修正の順番を待っています",
};

const agentGoneText =
  "次に動かすエージェントが消えたか、このタスクを見られないか、設定から外れたため、レビューの流れを止めました。";

const dropReasons: Partial<Record<NonNullable<Pull["dropReason"]>, string>> = {
  ci_failed: "CI が失敗したため",
  ci_timeout: "CI が 30 分で終わらなかったため",
  not_linked: "タスクに紐づかなかったため",
  no_app: "レビュー用の App が入っていないため",
  not_fixed: "修正が push されなかったため",
  one_per_repository: "1 つのリポジトリで一度に見られる PR は 1 つのため",
  not_reviewed: "レビューが書かれなかったため",
};

const commas = (n: number) => n.toLocaleString("en-US");

// 外した PR のうち、伝えるもの(閉じた・指摘が無かったものは伝えない)の理由
function dropText(p: Pull, maxLines: number | undefined): string | null {
  if (p.dropReason === undefined || p.dropReason === "closed" || p.dropReason === "clean") return null;
  if (p.dropReason !== "too_large") return dropReasons[p.dropReason] ?? null;
  const size = p.lines === undefined ? "変更が大きく" : `変更が ${commas(p.lines)} 行あり`;
  return `${size}、自動レビューの上限${maxLines === undefined ? "" : `(${commas(maxLines)} 行)`}を超えるため`;
}

function endedLines(flow: ReviewFlow, maxLines: number | undefined): { head: string; dropped: string[] } | null {
  const dropped = flow.pullRequests.flatMap((p) => {
    const why = dropText(p, maxLines);
    return why === null ? [] : [`${p.repository}#${p.number}: ${why}、見ていません`];
  });
  if (flow.endReason === "agent_gone") return { head: agentGoneText, dropped };
  if (flow.endReason !== "no_pull_request") return null;
  const action = flow.round > 1 ? "修正の後の確認" : "自動レビュー";
  const closed = flow.pullRequests.some((p) => p.dropReason === "closed");
  if (dropped.length === 0) return closed ? { head: `PR が閉じられたため、${action}をしませんでした。`, dropped } : null;
  return { head: `${action}をしませんでした。`, dropped };
}

export function ReviewFlowNotice({
  workspaceId,
  taskId,
  flows,
  canEdit,
  maxLines,
}: {
  workspaceId: string;
  taskId: string;
  // 新しい順
  flows: ReviewFlow[];
  // 流れをやめられる(owner・participant)
  canEdit: boolean;
  // 自動レビューの行数の上限(大きすぎて外した理由に添える。読めなければ省く)
  maxLines?: number;
}) {
  const cancel = useCancelReviewFlow(workspaceId, taskId);
  const id = useId();
  const waiting = flows.filter((f) => waitingText[f.phase] !== undefined);
  const latest = flows[0];
  const ended = latest?.phase === "ended" ? endedLines(latest, maxLines) : null;
  if (waiting.length === 0 && ended === null) return null;
  return (
    <div className="flex flex-col gap-1.5 pl-1 text-xs text-ink-sub">
      {waiting.map((f) => (
        <div key={f.id} className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <p id={`${id}-${f.id}`} className="m-0 min-w-0">
            {waitingText[f.phase]}
          </p>
          {canEdit && (
            <Button
              variant="ghost"
              size="sm"
              aria-describedby={`${id}-${f.id}`}
              loading={cancel.isPending && cancel.variables === f.id}
              onClick={() => cancel.mutate(f.id)}
            >
              やめる
            </Button>
          )}
        </div>
      ))}
      {ended !== null && (
        <div className="flex flex-col gap-1">
          <p className="m-0">{ended.head}</p>
          {ended.dropped.length > 0 && (
            <ul className="m-0 flex list-none flex-col gap-0.5 p-0">
              {ended.dropped.map((d) => (
                <li key={d}>{d}</li>
              ))}
            </ul>
          )}
        </div>
      )}
    </div>
  );
}
