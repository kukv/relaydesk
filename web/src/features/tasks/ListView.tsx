import { ChevronDown, ChevronRight, ListTree } from "lucide-react";
import { useEffect, useState, type ReactNode } from "react";
import { useShortcut } from "../../app/shortcuts";
import { spaClick } from "../../app/spaLink";
import { useIsNarrow } from "../../app/useIsNarrow";
import { Avatar, type AvatarKind } from "../../ui/Avatar";
import { AvatarStack } from "../../ui/AvatarStack";
import { ColorDot } from "../../ui/ColorDot";
import { cx } from "../../ui/cx";
import { EmptyState } from "../../ui/EmptyState";
import { Picker } from "../../ui/Picker";
import { Popover } from "../../ui/Popover";
import { StatusIcon } from "../../ui/StatusIcon";
import { assigneeChoices, assigneeName, toAssignees } from "./assignees";
import { isOverdue, shortDay } from "./dates";
import { StatusMenu } from "./StatusMenu";
import { TaskRowCompact, type ChildCount } from "./TaskRowCompact";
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
// キーボード: J・K で行を選び、Enter で開く、S でステータス、A で担当者、Esc で選択を外す

type Props = {
  workspaceId: string;
  // プロジェクトのタスクの全件(絞り込み・グループ分けはここで applyView する)
  tasks: Task[];
  ctx: ViewContext;
  state: ViewState;
  // Project.myRole が owner か participant(ステータス・担当者を変えられる)
  canEdit: boolean;
  onOpenTask: (taskKey: string) => void;
};

// rowKey はグループとタスクで決まる行の識別子。index は表示中の行の通し番号(J/K の選択に使う)
type Row = { task: Task; index: number; rowKey: string };
// 開いているメニューは行の識別子で持つ。番号で持つと、取り直しで並びが変わったときに別のタスクのメニューになる
type OpenMenu = { kind: "status" | "assignee"; rowKey: string } | null;

const finished = (c: Status["category"] | undefined) => c === "done" || c === "canceled";

function childCounts(tasks: Task[], statusOf: Map<string, Status>): Map<string, ChildCount> {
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

function assigneeItems(task: Task, ctx: ViewContext): { kind: AvatarKind; name: string }[] {
  return task.assignees.map((a) => ({ kind: a.kind, name: assigneeName(a, ctx.members, ctx.teams) }));
}

function AssigneesView({ items }: { items: { kind: AvatarKind; name: string }[] }) {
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

// 担当者を選ぶ Picker。開いている間は選んだ値を手元に持ち、選ぶたびに全体を送る
function AssigneePicker({ task, ctx, onChange }: { task: Task; ctx: ViewContext; onChange: (keys: string[]) => void }) {
  const [keys, setKeys] = useState(() => task.assignees.map((a) => a.id));
  return (
    <Picker
      items={assigneeChoices(ctx.members, ctx.teams)}
      getKey={(c) => c.key}
      getLabel={(c) => c.label}
      renderItem={(c) => (
        <>
          <Avatar kind={c.kind} name={c.label} size="sm" />
          {c.label}
        </>
      )}
      selected={keys}
      multiple
      onChange={(next) => {
        setKeys(next);
        onChange(next);
      }}
      placeholder="担当者を探す…"
    />
  );
}

const cellButton =
  "-mx-1.5 flex max-w-full min-w-0 items-center gap-1.5 rounded-control px-1.5 py-1 text-left hover:bg-ink/6 focus-visible:outline-2 focus-visible:outline-accent";

function GroupHeading({ group, ctx, compact }: { group: TaskGroup; ctx: ViewContext; compact: boolean }) {
  // 分類のグループには色が無いので、その分類で最初のステータスの色でアイコンを描く
  const color =
    group.color ??
    [...ctx.statuses].sort((a, b) => a.position - b.position).find((s) => s.category === group.category)?.color;
  return (
    <h2
      className={cx(
        "m-0 flex items-center gap-2 text-xs font-semibold",
        compact ? "px-1" : "border-b border-line bg-ground px-3 py-2",
      )}
    >
      {/* 見出しの名前と重ねて読まないよう、印は読み上げない */}
      <span aria-hidden="true" className="flex">
        {group.category && group.key === group.category ? (
          <StatusIcon category={group.category} color={color ?? "currentColor"} size={14} />
        ) : (
          group.color && <ColorDot color={group.color} />
        )}
      </span>
      {group.label}
      <span className="font-normal text-ink-sub tabular-nums">{group.tasks.length}</span>
    </h2>
  );
}

export function ListView({ workspaceId, tasks, ctx, state, canEdit, onOpenTask }: Props) {
  const narrow = useIsNarrow();
  const update = useUpdateTask(workspaceId);
  const [showFinished, setShowFinished] = useState(false);
  const [selected, setSelected] = useState<number | null>(null);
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
  const current = selected !== null && selected < rows.length ? selected : null;

  useEffect(() => {
    if (current === null) return;
    document.querySelector(`[data-row-index="${current}"]`)?.scrollIntoView?.({ block: "nearest" });
  }, [current]);

  const keyboard = !narrow && rows.length > 0;
  useShortcut("j", () => {
    if (keyboard) setSelected(current === null ? 0 : Math.min(current + 1, rows.length - 1));
  });
  useShortcut("k", () => {
    if (keyboard) setSelected(current === null ? 0 : Math.max(current - 1, 0));
  });
  useShortcut("Enter", (e) => {
    // ボタン・リンクの上の Enter はそれ自身の操作に任せる
    if (e.target instanceof Element && e.target.closest("a, button")) return;
    if (keyboard && current !== null) onOpenTask(rows[current].task.key);
  });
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
  useShortcut("Escape", () => setSelected(null));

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
    <button
      type="button"
      aria-expanded={showFinished}
      onClick={() => setShowFinished(!showFinished)}
      className="flex min-h-11 items-center gap-1.5 self-start rounded-control px-1 text-xs text-ink-sub hover:text-ink focus-visible:outline-2 focus-visible:outline-accent min-[840px]:min-h-0 min-[840px]:py-1"
    >
      {showFinished ? (
        <ChevronDown aria-hidden="true" className="size-3.5" strokeWidth={2} />
      ) : (
        <ChevronRight aria-hidden="true" className="size-3.5" strokeWidth={2} />
      )}
      {showFinished ? "完了・キャンセルを隠す" : `完了・キャンセル(${hiddenCount})を表示`}
    </button>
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

  const th = "border-b border-line bg-ground px-3 py-1.5 text-left text-xs font-medium text-ink-sub";
  const td = "h-9 border-b border-line-soft px-3 align-middle";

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
          <button
            type="button"
            aria-label={`ステータス: ${status?.name ?? "不明なステータス"}(${task.key})`}
            aria-keyshortcuts="S"
            className={cellButton}
          >
            {view}
          </button>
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
          <button
            type="button"
            aria-label={`担当者: ${names}(${task.key})`}
            aria-keyshortcuts="A"
            className={cellButton}
          >
            <AssigneesView items={items} />
          </button>
        }
      >
        <AssigneePicker
          task={task}
          ctx={ctx}
          onChange={(keys) =>
            update.mutate({
              task,
              patch: { assignees: toAssignees(keys, assigneeChoices(ctx.members, ctx.teams), task.assignees) },
            })
          }
        />
      </Popover>
    );
  };

  return (
    <div className="flex flex-col gap-3.5">
      {sections.map(({ group, rows }) => (
        <section key={group.key} className="overflow-hidden rounded-card border border-line bg-surface">
          <GroupHeading group={group} ctx={ctx} compact={false} />
          <div className="overflow-x-auto">
            <table className="w-full min-w-[860px] border-separate border-spacing-0 text-ui">
              <thead>
                <tr>
                  <th scope="col" className={cx(th, "w-24")}>
                    ID
                  </th>
                  <th scope="col" className={th}>
                    タイトル
                  </th>
                  <th scope="col" className={cx(th, "w-36")}>
                    ステータス
                  </th>
                  <th scope="col" className={cx(th, "w-40")}>
                    担当者
                  </th>
                  {ctx.properties.map((p) => (
                    <th key={p.id} scope="col" className={cx(th, "w-28")}>
                      {p.name}
                    </th>
                  ))}
                  <th scope="col" className={cx(th, "w-24")}>
                    期限
                  </th>
                </tr>
              </thead>
              <tbody className="[&>tr:last-child>td]:border-b-0">
                {rows.map(({ task, index, rowKey }) => {
                  const due = dueOf(task);
                  const count = children.get(task.id);
                  return (
                    <tr
                      key={task.id}
                      data-row-index={index}
                      aria-current={index === current ? "true" : undefined}
                      onClick={() => setSelected(index)}
                      className={cx(index === current ? "bg-accent-soft" : "hover:bg-accent-soft/50")}
                    >
                      <td className={cx(td, "text-ink-sub tabular-nums")}>{task.key}</td>
                      <td className={td}>
                        <div className="flex min-w-0 items-center gap-2">
                          <a
                            href={hrefOf(task)}
                            onClick={(e) => spaClick(e, () => onOpenTask(task.key))}
                            className="truncate font-medium text-ink no-underline hover:underline focus-visible:outline-2 focus-visible:outline-accent"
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
                          {task.labelIds.map((id) => {
                            const label = labelOf.get(id);
                            return (
                              label && (
                                <span
                                  key={id}
                                  className="inline-flex shrink-0 items-center gap-1 rounded-chip bg-ink/6 px-1.5 text-2xs text-ink"
                                >
                                  <ColorDot color={label.color} />
                                  {label.name}
                                </span>
                              )
                            );
                          })}
                        </div>
                      </td>
                      <td className={td}>{statusCell(task, rowKey)}</td>
                      <td className={td}>{assigneeCell(task, rowKey)}</td>
                      {ctx.properties.map((p) => (
                        <td key={p.id} className={td}>
                          <PropertyValue property={p} value={valueOf(task, p.id)} ctx={ctx} />
                        </td>
                      ))}
                      <td className={cx(td, "tabular-nums")}>
                        {due ? (
                          <span className={cx(due.overdue && "font-medium text-danger-ink")}>
                            {due.overdue && <span className="sr-only">期限切れ </span>}
                            {due.text}
                          </span>
                        ) : (
                          none
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </section>
      ))}
      {finishedToggle}
    </div>
  );
}
