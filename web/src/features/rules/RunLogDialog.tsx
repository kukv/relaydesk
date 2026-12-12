import { spaClick } from "../../app/spaLink";
import { Button } from "../../ui/Button";
import { cx } from "../../ui/cx";
import { Dialog } from "../../ui/Dialog";
import { ErrorState } from "../../ui/ErrorState";
import { Spinner } from "../../ui/Spinner";
import { dateTimeText } from "../tasks/dates";
import { outcomeText } from "./ruleText";
import { useRuleRuns, type Rule } from "./useRules";

/**
 * ルールの実行の記録(新しい順に 50 件ずつ)。開くたびに取り直す(ルールの記録は SSE で配られない)。
 * タスクのキーはタスクへのリンク。失敗などの補足(detail)は結果の文の後に添える。
 */
export function RunLogDialog({
  workspaceId,
  rule,
  onClose,
  onNavigate,
}: {
  workspaceId: string;
  rule: Rule;
  onClose: () => void;
  onNavigate: (href: string) => void;
}) {
  const query = useRuleRuns(workspaceId, rule.id);
  const runs = query.data?.pages.flat();

  let content;
  if (runs === undefined) {
    content = query.isError ? (
      <ErrorState
        message="実行の記録を読み込めませんでした"
        onRetry={() => void query.refetch()}
        retrying={query.isFetching}
      />
    ) : (
      <div className="flex justify-center p-6 text-ink-sub">
        <Spinner />
      </div>
    );
  } else if (runs.length === 0) {
    content = <p className="m-0 text-ui text-ink-sub">まだ動いていません</p>;
  } else {
    content = (
      <div className="flex flex-col gap-3">
        <ul aria-label="実行の記録" className="m-0 flex list-none flex-col p-0">
          {runs.map((run) => {
            const href = `/w/${workspaceId}/tasks/${run.taskKey}`;
            return (
              <li key={run.id} className="flex flex-col gap-0.5 border-b border-line-soft py-2 last:border-b-0">
                <div className="flex flex-wrap items-baseline gap-2">
                  <a
                    href={href}
                    onClick={(e) => spaClick(e, onNavigate)}
                    className="font-medium text-ink tabular-nums underline"
                  >
                    {run.taskKey}
                  </a>
                  <span className={cx(run.outcome === "failed" || run.outcome === "broken" ? "text-danger-ink" : "text-ink")}>
                    {outcomeText(run.outcome)}
                  </span>
                  <span className="ml-auto text-xs text-ink-sub tabular-nums">{dateTimeText(run.at)}</span>
                </div>
                {run.detail !== "" && <p className="m-0 text-xs text-ink-sub">{run.detail}</p>}
              </li>
            );
          })}
        </ul>
        {query.isFetchNextPageError && <p className="m-0 text-xs text-danger-ink">続きを読み込めませんでした</p>}
        {query.hasNextPage && (
          <div className="flex justify-center">
            <Button
              variant="secondary"
              size="sm"
              loading={query.isFetchingNextPage}
              onClick={() => void query.fetchNextPage()}
            >
              さらに表示
            </Button>
          </div>
        )}
      </div>
    );
  }

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()} title={`${rule.name} の実行の記録`}>
      {content}
    </Dialog>
  );
}
