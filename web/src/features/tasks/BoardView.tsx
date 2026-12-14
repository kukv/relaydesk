import {
  DndContext,
  DragOverlay,
  MouseSensor,
  TouchSensor,
  useDraggable,
  useDroppable,
  useSensor,
  useSensors,
  type Announcements,
  type DragEndEvent,
} from "@dnd-kit/core";
import { useQueryClient } from "@tanstack/react-query";
import { useState, type HTMLAttributes, type ReactNode } from "react";
import { BoardColumn, BoardInsertLine } from "../../ui/Board";
import { ColorDot } from "../../ui/ColorDot";
import { GroupHeading } from "../../ui/GroupHeading";
import { StatusIcon } from "../../ui/StatusIcon";
import { isOverdue, shortDay } from "./dates";
import { DuplicateOfDialog } from "./DuplicateOfDialog";
import { assigneeItems, childCounts } from "./ListView";
import { TaskCard } from "./TaskCard";
import { statusChangePatch, useUpdateTask, type TaskUpdateInput } from "./useTasks";
import {
  applyView,
  compareKey,
  type Property,
  type Status,
  type StatusCategory,
  type Task,
  type TaskGroup,
  type ViewContext,
  type ViewState,
} from "./view";

// 見本 A-board のボード表示。列はステータスか単一選択のプロパティの選択肢で、列の中はタスクの番号順(並び順は API に無い)。
// ドラッグは列をまたぐ移動(= ステータスかプロパティの値の変更)だけ。保存までは列を先に動かし、失敗したら戻す

export type BoardColumnDef = { key: string; label: string; category?: StatusCategory; color?: string };

// 「未設定」の列のキー(applyView のグループ分けの「未設定」と同じ)
const NONE = "none";

type Props = {
  workspaceId: string;
  // プロジェクトのタスクの全件(絞り込み・列分けはここで applyView する)
  tasks: Task[];
  ctx: ViewContext;
  state: ViewState;
  // Project.myRole が owner か participant(ドラッグで変えられる)
  canEdit: boolean;
  // GitHub 連携が有効なら、カードに PR の印を出す
  showPullRequests?: boolean;
  onOpenTask: (taskKey: string) => void;
};

/** 列の元にする単一選択のプロパティ。"status"・選んでいない・単一選択でない指定なら undefined(ステータスの列)。 */
function boardProperty(ctx: ViewContext, state: ViewState): Property | undefined {
  return ctx.properties.find((p) => p.id === state.board && p.type === "single_select");
}

/** ボードの列。ステータスなら並び順、プロパティならアーカイブしていない選択肢 + 「未設定」。 */
export function boardColumns(ctx: ViewContext, state: ViewState): BoardColumnDef[] {
  const property = boardProperty(ctx, state);
  if (property === undefined) {
    return [...ctx.statuses]
      .sort((a, b) => a.position - b.position)
      .map((s) => ({ key: s.id, label: s.name, category: s.category, color: s.color }));
  }
  return [
    ...property.options.filter((o) => !o.archived).map((o) => ({ key: o.id, label: o.name, color: o.color })),
    { key: NONE, label: "未設定" },
  ];
}

/** 列へ動かすときの PATCH の中身。state.board は boardColumns と同じく効く指定に直したものを渡す。重複扱いのステータスは statusChangePatch を使う。 */
export function moveToColumnPatch(columnKey: string, state: ViewState): TaskUpdateInput {
  if (state.board === "status") {
    return { statusId: columnKey };
  }
  return { properties: [{ propertyId: state.board, value: columnKey === NONE ? null : columnKey }] };
}

// 保存の前に一覧のキャッシュへ書く、動かした後のタスク
function movedTask(task: Task, patch: TaskUpdateInput): Task {
  if (patch.statusId !== undefined) {
    return { ...task, statusId: patch.statusId };
  }
  const changed = patch.properties ?? [];
  const ids = new Set(changed.map((p) => p.propertyId));
  return {
    ...task,
    properties: [...task.properties.filter((v) => !ids.has(v.propertyId)), ...changed.filter((p) => p.value !== null)],
  };
}

function columnIcon(column: { category?: StatusCategory; color?: string }): ReactNode {
  if (column.category) return <StatusIcon category={column.category} color={column.color ?? "currentColor"} size={14} />;
  return column.color && <ColorDot color={column.color} />;
}

function DroppableColumn({ id, disabled, label, heading, children }: {
  id: string;
  disabled: boolean;
  label: string;
  heading: ReactNode;
  children: ReactNode;
}) {
  const { setNodeRef } = useDroppable({ id, disabled });
  // 落とし先の判定は列の並びの高さいっぱいで取る(灰色の枠は中身の高さのまま。空の列にも横から落とせる)
  return (
    <div ref={setNodeRef} className="flex shrink-0 flex-col">
      <BoardColumn label={label} heading={heading}>
        {children}
      </BoardColumn>
    </div>
  );
}

function DraggableCard({ id, disabled, card }: {
  id: string;
  disabled: boolean;
  card: (drag: { ref: (el: HTMLElement | null) => void; dragProps?: HTMLAttributes<HTMLAnchorElement>; dragging: boolean }) => ReactNode;
}) {
  const { setNodeRef, listeners, isDragging } = useDraggable({ id, disabled });
  // attributes(role="button" など)は付けない。カードは詳細へのリンクのままにする
  return card({ ref: setNodeRef, dragProps: listeners as HTMLAttributes<HTMLAnchorElement> | undefined, dragging: isDragging });
}

export function BoardView({ workspaceId, tasks, ctx, state, canEdit, showPullRequests = false, onOpenTask }: Props) {
  const queryClient = useQueryClient();
  const update = useUpdateTask(workspaceId);
  const [activeId, setActiveId] = useState<string | null>(null);
  const [overKey, setOverKey] = useState<string | null>(null);
  // 重複扱いの列に落としたタスク。重複元を選ぶまで動かさない
  const [duplicateFor, setDuplicateFor] = useState<{ task: Task; status: Status } | null>(null);
  const sensors = useSensors(
    // クリックで詳細を開けるよう、少し動かしてから掴む。タッチは長押しで掴む(スクロールと分ける)
    useSensor(MouseSensor, { activationConstraint: { distance: 5 } }),
    useSensor(TouchSensor, { activationConstraint: { delay: 250, tolerance: 5 } }),
  );

  const property = boardProperty(ctx, state);
  // 列の元を効く指定に直す(URL に残った知らないプロパティはステータスの列)。列の中は番号順
  const board: ViewState = { ...state, board: property?.id ?? "status", sort: "key" };
  const columns = boardColumns(ctx, board);
  const groups = applyView(tasks, ctx, { ...board, group: property ? `property:${property.id}` : "status" });
  const groupOf = new Map(groups.map((g) => [g.key, g]));
  // 列に無い値(不明なステータス・削除された選択肢)のタスクも消さずに、落とせない列で出す
  const extra = groups.filter((g) => !columns.some((c) => c.key === g.key));

  const statusOf = new Map(ctx.statuses.map((s) => [s.id, s]));
  const labelOf = new Map(ctx.labels.map((l) => [l.id, l]));
  const children = childCounts(tasks, statusOf);
  const active = activeId === null ? undefined : tasks.find((t) => t.id === activeId);
  const columnLabel = (key: string) => columns.find((c) => c.key === key)?.label ?? key;
  const taskKey = (id: string | number) => tasks.find((t) => t.id === id)?.key ?? "";

  async function move(task: Task, patch: TaskUpdateInput) {
    const key = ["tasks", workspaceId, task.projectId];
    // 取り直しの結果で先に動かした列が上書きされないよう、走っている取得を止めてから書く
    await queryClient.cancelQueries({ queryKey: key });
    queryClient.setQueryData<Task[]>(key, (old) => old?.map((t) => (t.id === task.id ? movedTask(t, patch) : t)));
    try {
      await update.mutateAsync({ task, patch });
    } catch {
      // 通知は useUpdateTask が出す。ここでは列を元に戻すだけ
      queryClient.setQueryData<Task[]>(key, (old) => old?.map((t) => (t.id === task.id ? task : t)));
    }
  }

  /** カードを列に落としたとき。同じ列・列の外・落とせない列なら何もしない。重複扱いの列なら重複元を選ばせる。 */
  function handleDrop(taskId: string, columnKey: string | null) {
    if (!canEdit || columnKey === null || !columns.some((c) => c.key === columnKey)) return;
    const task = tasks.find((t) => t.id === taskId);
    if (task === undefined || groupOf.get(columnKey)?.tasks.some((t) => t.id === taskId)) return;
    const status = property === undefined ? statusOf.get(columnKey) : undefined;
    if (status?.duplicate) {
      setDuplicateFor({ task, status });
      return;
    }
    void move(task, moveToColumnPatch(columnKey, board));
  }

  function onDragEnd(e: DragEndEvent) {
    setActiveId(null);
    setOverKey(null);
    handleDrop(String(e.active.id), e.over ? String(e.over.id) : null);
  }

  const announcements: Announcements = {
    onDragStart: ({ active }) => `${taskKey(active.id)} を掴みました`,
    onDragOver: ({ active, over }) =>
      over ? `${taskKey(active.id)} を「${columnLabel(String(over.id))}」の上に動かしました` : undefined,
    onDragEnd: ({ active, over }) =>
      over ? `${taskKey(active.id)} を「${columnLabel(String(over.id))}」に落としました` : `${taskKey(active.id)} を離しました`,
    onDragCancel: ({ active }) => `${taskKey(active.id)} の移動をやめました`,
  };

  const renderColumn = (column: BoardColumnDef | TaskGroup, droppable: boolean) => {
    const columnTasks = groupOf.get(column.key)?.tasks ?? [];
    // 落とし先の挿入線は、カードが入る位置(番号順)に出す
    const insertAt =
      droppable && active !== undefined && overKey === column.key && !columnTasks.some((t) => t.id === active.id)
        ? columnTasks.filter((t) => compareKey(t, active) < 0).length
        : -1;
    const cards = columnTasks.map((task) => (
      <DraggableCard
        key={task.id}
        id={task.id}
        disabled={!canEdit}
        card={({ ref, dragProps, dragging }) => (
          <TaskCard
            ref={ref}
            dragProps={dragProps}
            variant={dragging ? "placeholder" : "default"}
            task={task}
            href={`/w/${workspaceId}/tasks/${task.key}`}
            onOpen={() => onOpenTask(task.key)}
            {...cardData(task)}
          />
        )}
      />
    ));
    if (insertAt >= 0) cards.splice(insertAt, 0, <BoardInsertLine key="insert" />);
    return (
      <DroppableColumn
        key={column.key}
        id={column.key}
        disabled={!droppable || !canEdit}
        label={column.label}
        heading={<GroupHeading icon={columnIcon(column)} label={column.label} count={columnTasks.length} />}
      >
        {cards}
      </DroppableColumn>
    );
  };

  function cardData(task: Task) {
    const finished = ["done", "canceled"].includes(statusOf.get(task.statusId)?.category ?? "");
    return {
      labels: task.labelIds.flatMap((id) => labelOf.get(id) ?? []),
      assignees: assigneeItems(task, ctx),
      childCount: children.get(task.id),
      pullRequests: showPullRequests ? task.pullRequests : undefined,
      due:
        task.dueDate === undefined
          ? undefined
          : { text: shortDay(task.dueDate, ctx.today), overdue: isOverdue(task.dueDate, ctx.today) && !finished },
    };
  }

  return (
    <>
      <DndContext
        sensors={sensors}
        accessibility={{
          announcements,
          screenReaderInstructions: { draggable: "カードをドラッグして別の列に落とすと、ステータスや値を変えられます" },
        }}
        onDragStart={(e) => setActiveId(String(e.active.id))}
        onDragOver={(e) => setOverKey(e.over ? String(e.over.id) : null)}
        onDragCancel={() => {
          setActiveId(null);
          setOverKey(null);
        }}
        onDragEnd={onDragEnd}
      >
        {/* 列は横に並べ、はみ出したら横にスクロールする。relative はカードの sr-only がこの欄を抜けて外側を横に伸ばさないように */}
        <div className="relative overflow-x-auto pb-2">
          <div className="flex gap-3">
            {columns.map((c) => renderColumn(c, true))}
            {extra.map((g) => renderColumn(g, false))}
          </div>
        </div>
        <DragOverlay>{active && <TaskCard variant="lifted" task={active} {...cardData(active)} />}</DragOverlay>
      </DndContext>
      {duplicateFor !== null && (
        <DuplicateOfDialog
          workspaceId={workspaceId}
          task={duplicateFor.task}
          open
          onOpenChange={(open) => {
            if (!open) setDuplicateFor(null);
          }}
          onSelect={(duplicateOf) => {
            void move(duplicateFor.task, statusChangePatch(duplicateFor.status, duplicateOf));
            setDuplicateFor(null);
          }}
        />
      )}
    </>
  );
}
