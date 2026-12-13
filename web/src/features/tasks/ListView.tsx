import { ChevronDown, ChevronRight, ListTree } from "lucide-react";
import { useState, type ReactNode } from "react";
import { isOverlayOpen, useShortcut } from "../../app/shortcuts";
import { spaClick } from "../../app/spaLink";
import { useIsNarrow } from "../../app/useIsNarrow";
import { Avatar, type AvatarKind } from "../../ui/Avatar";
import { AvatarStack } from "../../ui/AvatarStack";
import { Button } from "../../ui/Button";
import { Checkbox } from "../../ui/Checkbox";
import { ColorDot } from "../../ui/ColorDot";
import { cx } from "../../ui/cx";
import { EmptyState } from "../../ui/EmptyState";
import { GroupHeading as UiGroupHeading } from "../../ui/GroupHeading";
import { LabelChip } from "../../ui/LabelChip";
import { Popover } from "../../ui/Popover";
import { StatusIcon } from "../../ui/StatusIcon";
import { CellButton, keyColumnWidth, Table, Td, Th } from "../../ui/Table";
import { AssigneePicker } from "./AssigneePicker";
import { BulkActionBar } from "./BulkActionBar";
import { assigneeName } from "./assignees";
import { isOverdue, shortDay } from "./dates";
import { StatusMenu } from "./StatusMenu";
import { PullRequestBadge } from "./PullRequestBadge";
import { TaskRowCompact, type ChildCount } from "./TaskRowCompact";
import { useMultiSelection } from "./useMultiSelection";
import { useRowSelection } from "./useRowSelection";
import { useUpdateTask } from "./useTasks";
import {
  applyView,
  optionLabel,
  type Property,
  type Status,
  type Task,
  type TaskGroup,
  type ViewContext,
  type ViewState,
} from "./view";

// 見本 Main.dc.html のリスト表示(スマホは A-mobile.dc.html)。グループごとに表を 1 つ置き、
// 完了・キャンセルのグループは最初は畳んで「完了・キャンセル(N)を表示」で開く。
// キーボード: J・K で行を選び、Enter で開く、S でステータス、A で担当者、Esc で選択を外す。
// 編集できる PC の幅では、行をチェックボックス・X で複数選び、下の帯でまとめて変える

type Props = {
  workspaceId: string;
  projectId: string;
  // プロジェクトのタスクの全件(絞り込み・グループ分けはここで applyView する)
  tasks: Task[];
  ctx: ViewContext;
  state: ViewState;
  // Project.myRole が owner か participant(ステータス・担当者を変えられる)
  canEdit: boolean;
  // GitHub 連携が有効なら、行に PR の印を出す
  showPullRequests?: boolean;
  onOpenTask: (taskKey: string) => void;
};

// rowKey はグループとタスクで決まる行の識別子。index は表示中の行の通し番号(J/K の選択に使う)
type Row = { task: Task; index: number; rowKey: string };
// 開いているメニューは行の識別子で持つ。番号で持つと、取り直しで並びが変わったときに別のタスクのメニューになる
type OpenMenu = { kind: "status" | "assignee"; rowKey: string } | null;

const finished = (c: Status["category"] | undefined) => c === "done" || c === "canceled";

export function childCounts(tasks: Task[], statusOf: Map<string, Status>): Map<string, ChildCount> {
  const counts = new Map<string, ChildCount>();
  for (const t of tasks) {
    if (t.parentId === undefined) continue;
    const c = counts.get(t.parentId) ?? { done: 0, total: 0 };
    c.total += 1;
    if (statusOf.get(t.statusId)?.category === "done") c.done += 1;
    counts.set(t.parentId, c);
  }
  return counts;
}

function valueOf(task: Task, propertyId: string): unknown {
  return task.properties.find((v) => v.propertyId === propertyId)?.value ?? null;
}

const none = <span className="text-ink-sub">—</span>;

function PropertyValue({ property, value, ctx }: { property: Property; value: unknown; ctx: ViewContext }) {
  if (value === null || value === "" || (Array.isArray(value) && value.length === 0)) return none;
  switch (property.type) {
    case "single_select": {
      const o = optionLabel(property, value);
      return (
        <span className={cx("flex items-center gap-1.5", o.deleted && "text-ink-sub")}>
          {o.color && <ColorDot color={o.color} />}
          {o.label}
        </span>
      );
    }
    case "multi_select":
      return <>{(value as unknown[]).map((v) => optionLabel(property, v).label).join("、")}</>;
    case "person":
      return (
        <>
          {(value as unknown[])
            .map((id) => ctx.members.find((m) => m.principal.id === id)?.displayName ?? "不明なメンバー")
            .join("、")}
        </>
      );
    case "checkbox":
      return value === true ? <>はい</> : none;
    case "date":
      return <span className="tabular-nums">{shortDay(String(value), ctx.today)}</span>;
    case "number":
      return <span className="tabular-nums">{String(value)}</span>;
    default:
      return <span className="block truncate">{String(value)}</span>;
  }
}

export function assigneeItems(task: Task, ctx: Pick<ViewContext, "members" | "teams">): { kind: AvatarKind; name: string }[] {
  return task.assignees.map((a) => ({ kind: a.kind, name: assigneeName(a, ctx.members, ctx.teams) }));
}

export function AssigneesView({ items }: { items: { kind: AvatarKind; name: string }[] }) {
  if (items.length === 0) return <span className="text-ink-sub">未割り当て</span>;
  if (items.length === 1) {
    return (
      <span className="flex min-w-0 items-center gap-1.5">
        <Avatar kind={items[0].kind} name={items[0].name} size="sm" />
        <span className="truncate">{items[0].name}</span>
      </span>
    );
  }
  return <AvatarStack items={items} max={3} />;
}

function GroupHeading({ group, ctx, compact }: { group: TaskGroup; ctx: ViewContext; compact: boolean }) {
  // 分類のグループには色が無いので、その分類で最初のステータスの色でアイコンを描く
  const color =
    group.color ??
    [...ctx.statuses].sort((a, b) => a.position - b.position).find((s) => s.category === group.category)?.color;
  const icon =
    group.category && group.key === group.category ? (
      <StatusIcon category={group.category} color={color ?? "currentColor"} size={14} />
    ) : (
      group.color && <ColorDot color={group.color} />
    );
  return (
    <UiGroupHeading icon={icon} label={group.label} count={group.tasks.length} variant={compact ? "plain" : "bar"} />
  );
}

export function ListView({
  workspaceId,
  projectId,
  tasks,
  ctx,
  state,
  canEdit,
  showPullRequests = false,
  onOpenTask,
}: Props) {
  const narrow = useIsNarrow();
  const update = useUpdateTask(workspaceId);
  const [showFinished, setShowFinished] = useState(false);
  const [menu, setMenu] = useState<OpenMenu>(null);

  const statusOf = new Map(ctx.statuses.map((s) => [s.id, s]));
  const labelOf = new Map(ctx.labels.map((l) => [l.id, l]));
  const children = childCounts(tasks, statusOf);
  const groups = applyView(tasks, ctx, state);
  const collapsed = groups.filter((g) => g.collapsedByDefault);
  const hiddenCount = collapsed.reduce((n, g) => n + g.tasks.length, 0);
  const shown = groups.filter((g) => !g.collapsedByDefault || showFinished);

  // 表示中の行に通し番号を付ける(同じタスクが複数のグループに出ることがあるので、選択は番号で持つ)
  let next = 0;
  const sections = shown.map((group) => ({
    group,
    rows: group.tasks.map((task): Row => ({ task, index: next++, rowKey: `${group.key}:${task.id}` })),
  }));
  const rows = sections.flatMap((s) => s.rows);
  // ID の列の幅は、グループをまたいで表示中の最長のキーに揃える
  const keyWidth = keyColumnWidth(rows.map((r) => r.task.key));
  const { current, select } = useRowSelection(rows.length, !narrow, (i) => onOpenTask(rows[i].task.key));

  const keyboard = !narrow && rows.length > 0;
  // 開いたメニューの検索欄にキーの文字が入らないよう、既定の入力を止める
  useShortcut("s", (e) => {
    if (!(keyboard && canEdit && current !== null)) return;
    e.preventDefault();
    setMenu({ kind: "status", rowKey: rows[current].rowKey });
  });
  useShortcut("a", (e) => {
    if (!(keyboard && canEdit && current !== null)) return;
    e.preventDefault();
    setMenu({ kind: "assignee", rowKey: rows[current].rowKey });
  });

  // 複数選択(編集できる PC の幅だけ)。同じタスクが複数のグループに出ても、選択はタスクの ID で持つ
  const bulk = canEdit && !narrow;
  const { selectedIds, isSelected, toggle, setMany, clear } = useMultiSelection(rows.map((r) => r.task.id));
  useShortcut("x", (e) => {
    if (!(bulk && current !== null)) return;
    e.preventDefault();
    toggle(rows[current].task.id);
  });
  // メニュー・ダイアログが開いている間の Esc はそれを閉じるだけにし、選択は残す
  useShortcut("Escape", () => {
    if (!isOverlayOpen()) clear();
  });
  const taskOf = new Map(tasks.map((t) => [t.id, t]));
  const selectedTasks = bulk ? selectedIds.flatMap((id) => taskOf.get(id) ?? []) : [];
  // グループの見出しのチェックボックス: 全行が選ばれていれば true、一部なら不定
  const groupChecked = (groupRows: Row[]): boolean | "indeterminate" => {
    const n = groupRows.filter((r) => isSelected(r.task.id)).length;
    return n === 0 ? false : n === groupRows.length ? true : "indeterminate";
  };

  const hrefOf = (task: Task) => `/w/${workspaceId}/tasks/${task.key}`;
  const dueOf = (task: Task) =>
    task.dueDate === undefined
      ? undefined
      : {
          text: shortDay(task.dueDate, ctx.today),
          overdue: isOverdue(task.dueDate, ctx.today) && !finished(statusOf.get(task.statusId)?.category),
        };
  const menuOpen = (kind: "status" | "assignee", rowKey: string) =>
    menu !== null && menu.kind === kind && menu.rowKey === rowKey;
  const onMenuChange = (kind: "status" | "assignee", rowKey: string) => (open: boolean) =>
    setMenu(open ? { kind, rowKey } : null);

  if (groups.length === 0) {
    return <EmptyState title="条件に合うタスクはありません" description="絞り込みの条件を外すと、他のタスクも並びます" />;
  }

  const finishedToggle = collapsed.length > 0 && (
    <Button
      variant="ghost"
      size="sm"
      aria-expanded={showFinished}
      onClick={() => setShowFinished(!showFinished)}
      // スマホはタップ対象を 44px にする
      className="min-h-11 self-start min-[840px]:min-h-0"
    >
      {showFinished ? (
        <ChevronDown aria-hidden="true" className="size-3.5" strokeWidth={2} />
      ) : (
        <ChevronRight aria-hidden="true" className="size-3.5" strokeWidth={2} />
      )}
      {showFinished ? "完了・キャンセルを隠す" : `完了・キャンセル(${hiddenCount})を表示`}
    </Button>
  );

  if (narrow) {
    return (
      <div className="flex flex-col gap-3.5">
        {sections.map(({ group, rows }) => (
          <section key={group.key} className="flex flex-col gap-1.5">
            <GroupHeading group={group} ctx={ctx} compact />
            <div className="flex flex-col overflow-hidden rounded-card border border-line bg-surface">
              {rows.map(({ task }) => (
                <TaskRowCompact
                  key={task.id}
                  task={task}
                  href={hrefOf(task)}
                  onOpen={() => onOpenTask(task.key)}
                  status={statusOf.get(task.statusId)}
                  labels={task.labelIds.flatMap((id) => labelOf.get(id) ?? [])}
                  assignees={assigneeItems(task, ctx)}
                  childCount={children.get(task.id)}
                  pullRequests={showPullRequests ? task.pullRequests : undefined}
                  due={dueOf(task)}
                />
              ))}
            </div>
          </section>
        ))}
        {finishedToggle}
      </div>
    );
  }

  const statusCell = (task: Task, rowKey: string): ReactNode => {
    const status = statusOf.get(task.statusId);
    const view = (
      <>
        {status && <ColorDot color={status.color} />}
        <span className="truncate">{status?.name ?? "不明なステータス"}</span>
      </>
    );
    if (!canEdit) return <span className="flex items-center gap-1.5">{view}</span>;
    return (
      <StatusMenu
        workspaceId={workspaceId}
        task={task}
        statuses={ctx.statuses}
        onChange={(patch) => update.mutate({ task, patch })}
        open={menuOpen("status", rowKey)}
        onOpenChange={onMenuChange("status", rowKey)}
        trigger={
          <CellButton
            aria-label={`ステータス: ${status?.name ?? "不明なステータス"}(${task.key})`}
            aria-keyshortcuts="S"
          >
            {view}
          </CellButton>
        }
      />
    );
  };

  const assigneeCell = (task: Task, rowKey: string): ReactNode => {
    const items = assigneeItems(task, ctx);
    if (!canEdit) return <AssigneesView items={items} />;
    const names = items.length > 0 ? items.map((i) => i.name).join("、") : "未割り当て";
    return (
      <Popover
        label="担当者"
        open={menuOpen("assignee", rowKey)}
        onOpenChange={onMenuChange("assignee", rowKey)}
        trigger={
          <CellButton
            aria-label={`担当者: ${names}(${task.key})`}
            aria-keyshortcuts="A"
          >
            <AssigneesView items={items} />
          </CellButton>
        }
      >
        <AssigneePicker
          initial={task.assignees}
          members={ctx.members}
          teams={ctx.teams}
          onChange={(assignees) => update.mutate({ task, patch: { assignees } })}
        />
      </Popover>
    );
  };

  return (
    // 帯が最後の行を隠さないよう、選んでいる間は下に余白を足す
    <div className={cx("flex flex-col gap-3.5", selectedTasks.length > 0 && "pb-[216px] min-[840px]:pb-36")}>
      {sections.map(({ group, rows }) => (
        <section key={group.key} className="overflow-hidden rounded-card border border-line bg-surface">
          <GroupHeading group={group} ctx={ctx} compact={false} />
          <div className="overflow-x-auto">
            {/* 列の幅を固定し、残りをタイトルが使う(長ければ省略)。サイドメニューのある 840px の幅でも期限まで見えるように、
                固定の列とタイトルの最小(100px)の合計だけを最小の幅にし、プロパティの列が多いときだけ横にスクロールする */}
            {/* 452 は ID 以外の固定の列とタイトルの最小の合計(ID が 96px の時の 548 から引いた分) */}
            <Table className="table-fixed" minWidth={452 + keyWidth + (bulk ? 40 : 0) + 112 * ctx.properties.length}>
              <thead>
                <tr>
                  {bulk && (
                    <Th className="w-10">
                      <Checkbox
                        checked={groupChecked(rows)}
                        onCheckedChange={(on) => setMany(rows.map((r) => r.task.id), on)}
                        label={`${group.label} をすべて選ぶ`}
                        hideLabel
                      />
                    </Th>
                  )}
                  <Th style={{ width: keyWidth }}>ID</Th>
                  <Th>
                    タイトル
                  </Th>
                  <Th className="w-32">
                    ステータス
                  </Th>
                  <Th className="w-32">
                    担当者
                  </Th>
                  {ctx.properties.map((p) => (
                    <Th key={p.id} className="w-28 truncate">
                      {p.name}
                    </Th>
                  ))}
                  <Th className="w-24">
                    期限
                  </Th>
                </tr>
              </thead>
              <tbody>
                {rows.map(({ task, index, rowKey }) => {
                  const due = dueOf(task);
                  const count = children.get(task.id);
                  return (
                    <tr
                      key={task.id}
                      data-row-index={index}
                      aria-current={index === current ? "true" : undefined}
                      onClick={() => select(index)}
                      className={cx(index === current ? "bg-accent-soft" : "hover:bg-accent-soft/50")}
                    >
                      {bulk && (
                        // チェックボックスを押しても行のカーソルは動かさない
                        <Td onClick={(e) => e.stopPropagation()}>
                          <Checkbox
                            checked={isSelected(task.id)}
                            onCheckedChange={() => toggle(task.id)}
                            label={`${task.key} を選ぶ`}
                            hideLabel
                          />
                        </Td>
                      )}
                      <Td className="whitespace-nowrap text-ink-sub tabular-nums">{task.key}</Td>
                      <Td>
                        <div className="flex min-w-0 items-center gap-2 overflow-hidden">
                          <a
                            href={hrefOf(task)}
                            onClick={(e) => spaClick(e, () => onOpenTask(task.key))}
                            className="truncate font-medium text-ink no-underline hover:underline focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-accent"
                          >
                            {task.title}
                          </a>
                          {count && (
                            <span className="flex shrink-0 items-center gap-0.5 text-2xs text-ink-sub tabular-nums">
                              <ListTree aria-hidden="true" className="size-3" strokeWidth={2} />
                              <span className="sr-only">子タスク </span>
                              {count.done}/{count.total}
                            </span>
                          )}
                          {showPullRequests && <PullRequestBadge counts={task.pullRequests} />}
                          {task.labelIds.map((id) => {
                            const label = labelOf.get(id);
                            return (
                              label && <LabelChip key={id} name={label.name} color={label.color} />
                            );
                          })}
                        </div>
                      </Td>
                      <Td>{statusCell(task, rowKey)}</Td>
                      <Td>{assigneeCell(task, rowKey)}</Td>
                      {ctx.properties.map((p) => (
                        <Td key={p.id} className="truncate">
                          <PropertyValue property={p} value={valueOf(task, p.id)} ctx={ctx} />
                        </Td>
                      ))}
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
      {finishedToggle}
      {selectedTasks.length > 0 && (
        <BulkActionBar
          workspaceId={workspaceId}
          projectId={projectId}
          tasks={selectedTasks}
          ctx={ctx}
          onClear={clear}
        />
      )}
    </div>
  );
}
