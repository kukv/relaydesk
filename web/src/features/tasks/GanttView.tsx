import { useQueryClient } from "@tanstack/react-query";
import { Flag } from "lucide-react";
import {
  Fragment,
  useEffectEvent,
  useImperativeHandle,
  useLayoutEffect,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
  type Ref,
} from "react";
import { spaClick } from "../../app/spaLink";
import { useIsNarrow } from "../../app/useIsNarrow";
import {
  GANTT_NAME_WIDTH,
  GanttBar,
  GanttBarLabel,
  GanttBody,
  GanttChart,
  GanttDiamond,
  GanttGroupName,
  GanttHandle,
  GanttRow,
  GanttScaleLabel,
  GanttTaskName,
  GanttUnsetFrame,
} from "../../ui/Gantt";
import { diffDays, isOverdue, shortDay } from "./dates";
import { barOf, dayWidths, dragResult, ganttRange, ganttRows, type DragMode } from "./gantt";
import { useUpdateTask } from "./useTasks";
import { applyView, type Task, type ViewContext, type ViewState } from "./view";

// 見本 A-gantt のガント表示。行はマイルストーンでまとめ、バーのドラッグで期間を変える(日単位に丸める)。
// ドラッグは pointer イベントを自前で扱う。スマホと編集できないロールは閲覧だけ

export type GanttHandleRef = { scrollToToday: () => void };

type Props = {
  workspaceId: string;
  // プロジェクトのタスクの全件(絞り込みはここで applyView する)
  tasks: Task[];
  ctx: ViewContext;
  state: ViewState;
  // Project.myRole が owner か participant(ドラッグで変えられる)
  canEdit: boolean;
  onOpenTask: (taskKey: string) => void;
  // 「今日へ」(ツールバーと T キー)から呼ぶ
  ref?: Ref<GanttHandleRef>;
};

type Drag = { task: Task; mode: DragMode; delta: number };

// これより小さい横の動きはドラッグとみなさない(px)
const dragThreshold = 4;

export function GanttView({ workspaceId, tasks, ctx, state, canEdit, onOpenTask, ref }: Props) {
  const narrow = useIsNarrow();
  const canDrag = canEdit && !narrow;
  const queryClient = useQueryClient();
  const update = useUpdateTask(workspaceId);
  const scroller = useRef<HTMLDivElement>(null);
  // ドラッグ中のタスクと動かした日数。離すまでは表示だけを変える
  const [drag, setDrag] = useState<Drag | null>(null);
  // 枠の幅(px)。中身の幅を変えても変わらないので、開いたときとウィンドウの大きさが変わったときに測る
  const [viewWidth, setViewWidth] = useState(0);
  useLayoutEffect(() => {
    const el = scroller.current;
    if (el === null) return;
    const measure = () => setViewWidth(el.clientWidth);
    measure();
    window.addEventListener("resize", measure);
    return () => window.removeEventListener("resize", measure);
  }, []);

  // 絞り込みだけを使う(マイルストーンのグループ分けは 1 タスク 1 つなので重ならない)
  const visible = applyView(tasks, ctx, { ...state, group: "milestone", sort: "key" }).flatMap((g) => g.tasks);
  const rows = ganttRows(visible, ctx.milestones);
  const dayWidth = dayWidths[state.scale];
  // 時間軸が枠より短いと右に空きが出るので、枠の幅に入る日数まで範囲を延ばす
  const minDays = Math.ceil(Math.max(0, viewWidth - GANTT_NAME_WIDTH[narrow ? "narrow" : "wide"]) / dayWidth);
  const range = ganttRange(visible, ctx.milestones, state.scale, ctx.today, minDays);
  const width = (diffDays(range.start, range.end) + 1) * dayWidth;
  const todayLeft = diffDays(range.start, ctx.today) * dayWidth;
  const columns = range.columns.map((c, i) => {
    const left = diffDays(range.start, c.day) * dayWidth;
    const next = range.columns[i + 1]?.day;
    return { ...c, left, width: next === undefined ? width - left : diffDays(c.day, next) * dayWidth };
  });
  const statusOf = new Map(ctx.statuses.map((s) => [s.id, s]));

  function scrollToToday() {
    const el = scroller.current;
    // 今日が時間軸の真ん中あたりに来るように(左の名前の列の分だけ右に寄せる)
    if (el) el.scrollLeft = Math.max(0, todayLeft - el.clientWidth / 3);
  }
  useImperativeHandle(ref, () => ({ scrollToToday }));
  // 開いたときと目盛りを変えたときに今日へ寄せる
  const onScale = useEffectEvent(scrollToToday);
  useLayoutEffect(() => onScale(), [state.scale]);

  async function save(task: Task, dates: { startDate: string; dueDate: string }) {
    const key = ["tasks", workspaceId, task.projectId];
    // 離した位置のまま表示し、失敗したら戻す(ボードと同じ)
    await queryClient.cancelQueries({ queryKey: key });
    queryClient.setQueryData<Task[]>(key, (old) => old?.map((t) => (t.id === task.id ? { ...t, ...dates } : t)));
    try {
      await update.mutateAsync({ task, patch: dates });
    } catch {
      // 通知は useUpdateTask が出す
      queryClient.setQueryData<Task[]>(key, (old) => old?.map((t) => (t.id === task.id ? task : t)));
    }
  }

  function startDrag(e: ReactPointerEvent, task: Task, mode: DragMode) {
    if (!canDrag || e.button !== 0) return;
    e.preventDefault();
    const startX = e.clientX;
    let delta = 0;
    let moved = false;
    setDrag({ task, mode, delta });
    const onMove = (ev: PointerEvent) => {
      // 手ぶれ程度の動きはクリックとみなす(点線の枠をクリックしただけで今日の 1 日を書き込まない)
      if (Math.abs(ev.clientX - startX) >= dragThreshold) moved = true;
      // 日単位に丸める
      delta = Math.round((ev.clientX - startX) / dayWidth);
      setDrag({ task, mode, delta });
    };
    const finish = (commit: boolean) => {
      window.removeEventListener("pointermove", onMove);
      window.removeEventListener("pointerup", onUp);
      window.removeEventListener("pointercancel", onCancel);
      setDrag(null);
      if (!commit || !moved) return;
      const next = dragResult(task, mode, delta, ctx.today);
      // 期間が変わらなければ送らない。片方だけの日付は dragResult が両方を埋めるので、動かさなかったときの結果と比べる
      const base = dragResult(task, mode, 0, ctx.today);
      if (mode !== "set" && next.startDate === base.startDate && next.dueDate === base.dueDate) return;
      void save(task, next);
    };
    const onUp = () => finish(true);
    const onCancel = () => finish(false);
    window.addEventListener("pointermove", onMove);
    window.addEventListener("pointerup", onUp);
    window.addEventListener("pointercancel", onCancel);
  }

  function renderTask(original: Task) {
    const dragging = drag?.task.id === original.id ? drag : null;
    const task = dragging
      ? { ...original, ...dragResult(dragging.task, dragging.mode, dragging.delta, ctx.today) }
      : original;
    const bar = barOf(task, range, dayWidth);
    const color = statusOf.get(task.statusId)?.color ?? "currentColor";
    const category = statusOf.get(task.statusId)?.category;
    const finished = category === "done" || category === "canceled";
    const href = `/w/${workspaceId}/tasks/${task.key}`;

    let timeline;
    if (bar.kind === "unset") {
      timeline = (
        <GanttUnsetFrame
          left={todayLeft}
          draggable={canDrag}
          title={`${task.key} の${canDrag ? "期間を決める" : "期間なし"}`}
          onPointerDown={(e) => startDrag(e, original, "set")}
        >
          {canDrag ? "ドラッグで期間を決める" : "期間なし"}
        </GanttUnsetFrame>
      );
    } else {
      const start = task.startDate ?? task.dueDate ?? "";
      const due = task.dueDate ?? start;
      const text = start === due ? shortDay(due, ctx.today) : `${shortDay(start, ctx.today)} – ${shortDay(due, ctx.today)}`;
      const overdue = task.dueDate !== undefined && isOverdue(task.dueDate, ctx.today) && !finished;
      timeline = (
        <>
          <GanttBar
            left={bar.left}
            width={bar.width}
            color={color}
            label={task.title}
            draggable={canDrag}
            dragging={dragging !== null}
            title={`${task.key} ${text}`}
            onPointerDown={(e) => startDrag(e, original, "move")}
          />
          {canDrag && (
            <>
              <GanttHandle
                left={bar.left}
                color={color}
                title={`${task.key} の開始日`}
                onPointerDown={(e) => startDrag(e, original, "start")}
              />
              <GanttHandle
                left={bar.left + bar.width}
                color={color}
                title={`${task.key} の期限`}
                onPointerDown={(e) => startDrag(e, original, "end")}
              />
            </>
          )}
          <GanttBarLabel left={bar.left + bar.width + 8} overdue={overdue}>
            {overdue ? `期限切れ ${text}` : text}
          </GanttBarLabel>
        </>
      );
    }

    return (
      <GanttRow
        key={original.id}
        variant="task"
        width={width}
        name={
          <GanttTaskName
            href={href}
            taskKey={task.key}
            title={task.title}
            onClick={(e) => spaClick(e, () => onOpenTask(task.key))}
          />
        }
      >
        {timeline}
      </GanttRow>
    );
  }

  return (
    <GanttChart ref={scroller} aria-label="ガント">
      <div className="w-max">
        <GanttRow variant="header" width={width} name="タスク">
          {columns.map((c) => (
            <GanttScaleLabel key={c.day} left={c.left} width={c.width}>
              {c.label}
            </GanttScaleLabel>
          ))}
        </GanttRow>
        <GanttBody lines={columns.map((c) => c.left)} today={{ left: todayLeft, label: shortDay(ctx.today, ctx.today) }}>
          {rows.map(({ milestone, tasks: rowTasks }) => (
            <Fragment key={milestone?.id ?? "none"}>
              <GanttRow
                variant="group"
                width={width}
                name={
                  milestone ? (
                    <GanttGroupName
                      icon={<Flag className="size-3.5" strokeWidth={2} />}
                      label={milestone.name}
                      detail={milestone.dueDate && `期限 ${shortDay(milestone.dueDate, ctx.today)}`}
                    />
                  ) : (
                    <GanttGroupName label="マイルストーンなし" />
                  )
                }
              >
                {milestone?.dueDate && (
                  <GanttDiamond
                    // ◆は期限の日の真ん中に置く
                    left={diffDays(range.start, milestone.dueDate) * dayWidth + dayWidth / 2}
                    label={`${milestone.name}の期限 ${shortDay(milestone.dueDate, ctx.today)}`}
                  />
                )}
              </GanttRow>
              {rowTasks.map(renderTask)}
            </Fragment>
          ))}
        </GanttBody>
      </div>
    </GanttChart>
  );
}
