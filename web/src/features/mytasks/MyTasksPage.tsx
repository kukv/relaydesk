import { ArrowRight, Calendar, CalendarCheck, CircleAlert, ListTodo, SquareDashed } from "lucide-react";
import type { ReactNode } from "react";
import { spaClick } from "../../app/spaLink";
import { useIsNarrow } from "../../app/useIsNarrow";
import { ColorDot } from "../../ui/ColorDot";
import { cx } from "../../ui/cx";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { GroupHeading } from "../../ui/GroupHeading";
import { LabelChip } from "../../ui/LabelChip";
import { PROJECT_MARK_GAP_PX, PROJECT_MARK_PX, ProjectMark } from "../../ui/ProjectMark";
import { Spinner } from "../../ui/Spinner";
import { keyColumnWidth, Table, Td, Th } from "../../ui/Table";
import { useProjects } from "../project/useProjects";
import { isOverdue, shortDay, todayString } from "../tasks/dates";
import { assigneeItems, AssigneesView } from "../tasks/ListView";
import { TaskRowCompact } from "../tasks/TaskRowCompact";
import { useRowSelection } from "../tasks/useRowSelection";
import { useLabels, useStatuses, useTeams } from "../tasks/useTasks";
import type { Task } from "../tasks/view";
import { useMembers } from "../workspace/useMembers";
import { dueBucket, dueBuckets, type DueBucket } from "./dueBuckets";
import { useMyTasks } from "./useMyTasks";

// マイタスク(見本 A-mytasks、デザイン §8.3)。自分の担当と、自分が入っているチームの担当を 1 つの一覧にし、
// 期限でまとめる。どのタスクを出すかはサーバ(my-tasks)が決め、担当者の欄はタスクの担当者をそのまま出す
// (チームはアバターが角丸四角)。完了・キャンセルの分類のタスクは出さない(見本の既定の「完了を除く」)。
// 見本の絞り込み・グループ・並べ替えと優先度の列は作らない(指示書の列だけ)。値は読むだけで、変えるのは詳細で。
// キーボード: J・K で行を選び、Enter で開き、Esc で選択を外す(リストと同じ)

type Props = {
  workspaceId: string;
  onOpenTask: (taskKey: string) => void;
};

const icons: Record<DueBucket, ReactNode> = {
  overdue: <CircleAlert className="size-3.5 text-danger-ink" strokeWidth={2} />,
  today: <CalendarCheck className="size-3.5 text-accent-hover" strokeWidth={2} />,
  "this-week": <Calendar className="size-3.5 text-ink-sub" strokeWidth={2} />,
  later: <ArrowRight className="size-3.5 text-ink-sub" strokeWidth={2} />,
  none: <SquareDashed className="size-3.5 text-ink-sub" strokeWidth={2} />,
};

const none = <span className="text-ink-sub">—</span>;

export function MyTasksPage({ workspaceId, onOpenTask }: Props) {
  return (
    <div className="flex flex-col gap-3.5 px-4 pt-4 pb-7 min-[840px]:px-6">
      <MyTasksBody workspaceId={workspaceId} onOpenTask={onOpenTask} />
    </div>
  );
}

function Heading({ summary }: { summary?: string }) {
  return (
    <header className="flex flex-wrap items-baseline gap-2.5">
      <h1 className="m-0 text-lg font-semibold">マイタスク</h1>
      {summary !== undefined && <span className="text-xs text-ink-sub tabular-nums">{summary}</span>}
    </header>
  );
}

function MyTasksBody({ workspaceId, onOpenTask }: Props) {
  const narrow = useIsNarrow();
  const queries = {
    tasks: useMyTasks(workspaceId),
    statuses: useStatuses(workspaceId),
    projects: useProjects(workspaceId),
    members: useMembers(workspaceId),
    teams: useTeams(workspaceId),
    labels: useLabels(workspaceId),
  };
  const { tasks, statuses, projects, members, teams, labels } = queries;
  const statusOf = new Map((statuses.data ?? []).map((s) => [s.id, s]));
  const today = todayString();

  // 完了・キャンセルを除き、期限のまとまりごとに期限の早い順(同じならサーバの順 = プロジェクトの作成順・番号順)
  const open = (tasks.data ?? []).filter((t) => {
    const category = statusOf.get(t.statusId)?.category;
    return category !== "done" && category !== "canceled";
  });
  let next = 0;
  const sections = dueBuckets
    .map((bucket) => ({
      ...bucket,
      tasks: open
        .filter((t) => dueBucket(t.dueDate ?? null, today) === bucket.key)
        .sort((a, b) => (a.dueDate ?? "").localeCompare(b.dueDate ?? "")),
    }))
    .filter((s) => s.tasks.length > 0)
    // 表示中の行に通し番号を付ける(J・K の選択)
    .map((s) => ({ ...s, rows: s.tasks.map((task) => ({ task, index: next++ })) }));
  const rows = sections.flatMap((s) => s.rows);
  // ID の列の幅は、全グループで表示中の最長のキーに揃える。印と gap の分を足す
  const keyWidth = keyColumnWidth(rows.map((r) => r.task.key), PROJECT_MARK_PX + PROJECT_MARK_GAP_PX);
  const { current, select } = useRowSelection(rows.length, !narrow, (i) => onOpenTask(rows[i].task.key));

  const all = Object.values(queries);
  // 前の値がある取り直しの失敗では描き続ける(一覧と入力中のダイアログを消さない)
  const failed = all.filter((q) => q.isError && q.data === undefined);
  if (failed.length > 0) {
    return (
      <>
        <Heading />
        <ErrorState
          message="マイタスクを読み込めませんでした。通信の状態を確かめて、再試行してください"
          onRetry={() => failed.forEach((q) => void q.refetch())}
          retrying={all.some((q) => q.isFetching)}
        />
      </>
    );
  }
  if (
    tasks.data === undefined ||
    statuses.data === undefined ||
    projects.data === undefined ||
    members.data === undefined ||
    teams.data === undefined ||
    labels.data === undefined
  ) {
    return (
      <>
        <Heading />
        <div className="flex justify-center p-6 text-ink-sub">
          <Spinner />
        </div>
      </>
    );
  }

  const projectOf = new Map(projects.data.map((p) => [p.id, p]));
  const labelOf = new Map(labels.data.map((l) => [l.id, l]));
  const names = { members: members.data, teams: teams.data };
  const projectCount = new Set(open.map((t) => t.projectId)).size;
  const summary = `自分と、自分が入っているチームの担当 · ${projectCount} プロジェクト · ${open.length} 件`;

  if (open.length === 0) {
    return (
      <>
        <Heading summary={summary} />
        <EmptyState
          icon={<ListTodo aria-hidden="true" className="size-7" strokeWidth={1.6} />}
          title="担当のタスクはありません"
          description="自分か、自分が入っているチームに割り当てられたタスクがここに並びます"
        />
      </>
    );
  }

  const hrefOf = (task: Task) => `/w/${workspaceId}/tasks/${task.key}`;
  const dueOf = (task: Task) =>
    task.dueDate === undefined
      ? undefined
      : { text: shortDay(task.dueDate, today), overdue: isOverdue(task.dueDate, today) };
  const labelsOf = (task: Task) => task.labelIds.flatMap((id) => labelOf.get(id) ?? []);

  if (narrow) {
    return (
      <>
        <Heading summary={summary} />
        {sections.map(({ key, label, rows }) => (
          <section key={key} className="flex flex-col gap-1.5">
            <GroupHeading icon={icons[key]} label={label} count={rows.length} />
            <div className="flex flex-col overflow-hidden rounded-card border border-line bg-surface">
              {rows.map(({ task }) => (
                <TaskRowCompact
                  key={task.id}
                  task={task}
                  href={hrefOf(task)}
                  onOpen={() => onOpenTask(task.key)}
                  status={statusOf.get(task.statusId)}
                  labels={labelsOf(task)}
                  assignees={assigneeItems(task, names)}
                  due={dueOf(task)}
                />
              ))}
            </div>
          </section>
        ))}
      </>
    );
  }

  return (
    <>
      <Heading summary={summary} />
      {sections.map(({ key, label, rows }) => (
        <section key={key} className="overflow-hidden rounded-card border border-line bg-surface">
          <GroupHeading icon={icons[key]} label={label} count={rows.length} variant="bar" />
          <div className="overflow-x-auto">
            {/* 列の幅を固定し、残りをタイトルが使う(長ければ省略)。サイドメニューのある狭い幅(1100px 未満)では
                プロジェクトの列を出さず、ID・タイトル・ステータス・担当者・期限を横のスクロールなしで見せる(キーの接頭辞でプロジェクトは分かる) */}
            {/* 最小の幅: ID + ステータス 128 + 担当者 128 + 期限 96 + タイトルの下限 100(プロジェクトの列は 1100px 以上でだけ出るので数えない) */}
            <Table className="table-fixed" minWidth={keyWidth + 452}>
              <thead>
                <tr>
                  <Th style={{ width: keyWidth }}>ID</Th>
                  <Th>タイトル</Th>
                  <Th className="w-32 max-[1099px]:hidden">プロジェクト</Th>
                  <Th className="w-32">ステータス</Th>
                  <Th className="w-32">担当者</Th>
                  <Th className="w-24">期限</Th>
                </tr>
              </thead>
              <tbody>
                {rows.map(({ task, index }) => {
                  const status = statusOf.get(task.statusId);
                  const due = dueOf(task);
                  return (
                    <tr
                      key={task.id}
                      data-row-index={index}
                      aria-current={index === current ? "true" : undefined}
                      onClick={() => select(index)}
                      className={cx(index === current ? "bg-accent-soft" : "hover:bg-accent-soft/50")}
                    >
                      <Td className="whitespace-nowrap text-ink-sub tabular-nums">
                        <span className="flex items-center gap-1.5">
                          <ProjectMark />
                          {task.key}
                        </span>
                      </Td>
                      <Td>
                        <div className="flex min-w-0 items-center gap-2 overflow-hidden">
                          <a
                            href={hrefOf(task)}
                            onClick={(e) => spaClick(e, () => onOpenTask(task.key))}
                            className="truncate font-medium text-ink no-underline hover:underline focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-accent"
                          >
                            {task.title}
                          </a>
                          {labelsOf(task).map((l) => (
                            <LabelChip key={l.id} name={l.name} color={l.color} />
                          ))}
                        </div>
                      </Td>
                      <Td className="text-ink-sub max-[1099px]:hidden">
                        <span className="block truncate">{projectOf.get(task.projectId)?.name ?? "—"}</span>
                      </Td>
                      <Td>
                        <span className="flex items-center gap-1.5">
                          {status && <ColorDot color={status.color} />}
                          <span className="truncate">{status?.name ?? "不明なステータス"}</span>
                        </span>
                      </Td>
                      <Td>
                        <AssigneesView items={assigneeItems(task, names)} />
                      </Td>
                      <Td className="truncate tabular-nums">
                        {due ? (
                          <span className={cx(due.overdue && "font-medium text-danger-ink")}>
                            {due.overdue && <span className="sr-only">期限切れ </span>}
                            {due.text}
                          </span>
                        ) : (
                          none
                        )}
                      </Td>
                    </tr>
                  );
                })}
              </tbody>
            </Table>
          </div>
        </section>
      ))}
    </>
  );
}
