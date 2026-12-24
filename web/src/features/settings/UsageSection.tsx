import { ChartNoAxesColumn, ChevronLeft, ChevronRight } from "lucide-react";
import { useId, useState, type ReactNode } from "react";
import type { components } from "../../api/schema.gen";
import { spaClick } from "../../app/spaLink";
import { Avatar } from "../../ui/Avatar";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { IconButton } from "../../ui/IconButton";
import { SettingsSection } from "../../ui/Settings";
import { Spinner } from "../../ui/Spinner";
import { Table, Td, Th } from "../../ui/Table";
import { monthLabel, shiftMonth } from "./usageMonth";
import { useAgentUsage, type AgentUsageReport } from "./useSettings";

type Spend = components["schemas"]["AgentUsageSpend"];

const num = (n: number) => n.toLocaleString("ja-JP");

const touch = "max-[839px]:size-11";

/** エージェントのトークンの使用量: 月の切り替えと、合計・エージェントごと・タスクごと。メンバーなら誰でも見られる。 */
export function UsageSection({
  workspaceId,
  onNavigate,
}: {
  workspaceId: string;
  onNavigate: (href: string) => void;
}) {
  // undefined は今月。今月がいつかはサーバが決める
  const [picked, setPicked] = useState<string>();
  const thisMonth = useAgentUsage(workspaceId).data?.month;
  const usage = useAgentUsage(workspaceId, picked);
  const month = picked ?? thisMonth;
  const move = (by: number) => {
    if (month === undefined) return;
    const next = shiftMonth(month, by);
    setPicked(next === thisMonth ? undefined : next);
  };
  return (
    <SettingsSection
      title="使用量"
      description="エージェントが使ったトークンです。月の予算と同じ重み付きの合計で数え、月は UTC で区切ります。中止や失敗で記録に残らなかった呼び出しの分は入りません(予算には数えます)"
      action={
        month !== undefined && (
          <div className="flex items-center gap-2">
            <IconButton
              className={touch}
              label="前の月"
              icon={<ChevronLeft aria-hidden="true" className="size-4" strokeWidth={2} />}
              onClick={() => move(-1)}
            />
            <span aria-live="polite" className="min-w-24 text-center text-ui font-medium tabular-nums">
              {monthLabel(month)}
            </span>
            <IconButton
              className={touch}
              label="次の月"
              icon={<ChevronRight aria-hidden="true" className="size-4" strokeWidth={2} />}
              disabled={thisMonth === undefined || month >= thisMonth}
              onClick={() => move(1)}
            />
          </div>
        )
      }
    >
      {usage.data !== undefined ? (
        <Report report={usage.data} workspaceId={workspaceId} onNavigate={onNavigate} />
      ) : usage.isError ? (
        <ErrorState
          message="使用量を読み込めませんでした"
          onRetry={() => void usage.refetch()}
          retrying={usage.isFetching}
        />
      ) : (
        <div className="flex justify-center p-6 text-ink-sub">
          <Spinner />
        </div>
      )}
    </SettingsSection>
  );
}

function Report({
  report,
  workspaceId,
  onNavigate,
}: {
  report: AgentUsageReport;
  workspaceId: string;
  onNavigate: (href: string) => void;
}) {
  const { total, monthlyTokenBudget: budget, agents, tasks, otherTasks } = report;
  const used = num(total.tokens);
  return (
    <>
      <p className="m-0 text-base font-semibold tabular-nums">
        {budget === undefined
          ? `${used} トークン`
          : `${used} / ${num(budget)} トークン(${Math.floor((total.tokens / budget) * 100)}%)`}
      </p>
      {total.tokens === 0 ? (
        <EmptyState
          icon={<ChartNoAxesColumn aria-hidden="true" className="size-7" strokeWidth={1.6} />}
          title="この月に使ったトークンはありません"
        />
      ) : (
        <>
          <SpendTable title="エージェントごと" head="エージェント">
            {agents.map((a) => (
              <SpendRow key={a.agent?.name ?? ""} spend={a.spend}>
                {a.agent === undefined ? (
                  <span className="text-ink-sub">削除したエージェント</span>
                ) : (
                  <span className="flex min-w-0 items-center gap-2">
                    <Avatar kind="agent" name={a.agent.displayName} />
                    <span className="truncate">{a.agent.displayName}</span>
                  </span>
                )}
              </SpendRow>
            ))}
          </SpendTable>
          <SpendTable
            title="タスクごと"
            head="タスク"
            note="多い順に 20 件まで出します。残りと、見られないタスク・削除したタスクは「その他」にまとめます"
          >
            {tasks.map((t) => (
              <SpendRow key={t.taskId} spend={t.spend}>
                <a
                  href={`/w/${workspaceId}/tasks/${t.key}`}
                  aria-label={`${t.key} ${t.title}`}
                  onClick={(e) => spaClick(e, onNavigate)}
                  className="flex min-w-0 items-center gap-2 rounded-control text-ink no-underline hover:underline focus-visible:outline-2 focus-visible:outline-accent max-[839px]:min-h-11"
                >
                  <span className="shrink-0 text-ink-sub tabular-nums">{t.key}</span>
                  <span className="truncate">{t.title}</span>
                </a>
              </SpendRow>
            ))}
            {otherTasks.tokens > 0 && (
              <SpendRow spend={otherTasks}>
                <span className="text-ink-sub">その他</span>
              </SpendRow>
            )}
          </SpendTable>
        </>
      )}
    </>
  );
}

function SpendTable({
  title,
  head,
  note,
  children,
}: {
  title: string;
  head: string;
  note?: string;
  children: ReactNode;
}) {
  const id = useId();
  return (
    <section aria-labelledby={id} className="flex flex-col gap-2 pt-2">
      <h3 id={id} className="m-0 text-ui font-semibold">
        {title}
      </h3>
      {note !== undefined && <p className="m-0 text-xs text-ink-sub">{note}</p>}
      <div className="overflow-hidden rounded-card border border-line bg-surface">
        <Table className="table-fixed">
          <thead>
            <tr>
              <Th>{head}</Th>
              <Th className="w-28 text-right">トークン</Th>
              <Th className="w-20 text-right">実行</Th>
            </tr>
          </thead>
          <tbody>{children}</tbody>
        </Table>
      </div>
    </section>
  );
}

function SpendRow({ spend, children }: { spend: Spend; children: ReactNode }) {
  return (
    <tr>
      <Td>{children}</Td>
      <Td className="text-right tabular-nums">{num(spend.tokens)}</Td>
      <Td className="text-right tabular-nums">{`${num(spend.runs)} 回`}</Td>
    </tr>
  );
}
