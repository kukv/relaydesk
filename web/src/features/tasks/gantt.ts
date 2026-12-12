import { addDays, diffDays, parseDay } from "./dates";
import type { Milestone, Task, ViewState } from "./view";

// ガント表示の計算。日付は `YYYY-MM-DD` の文字列のまま扱い、日数の計算は dates.ts に任せる。
// 期間は startDate〜dueDate(両端を含む)。片方だけなら 1 日、両方無ければ未設定。

export type GanttScale = ViewState["scale"];
export type GanttRange = { start: string; end: string; columns: { day: string; label: string }[] };
export type DragMode = "move" | "start" | "end" | "set";

/** 1 日の幅(px)。 */
export const dayWidths: Record<GanttScale, number> = { day: 32, week: 16, month: 5 };

function mondayOf(s: string): string {
  // 月曜始まり(view.ts の「今週」と同じ)
  return addDays(s, -((parseDay(s).getDay() + 6) % 7));
}

function firstOfMonth(s: string): string {
  return `${s.slice(0, 8)}01`;
}

function nextMonth(s: string): string {
  // 月の 1 日から 31 日後は必ず次の月
  return firstOfMonth(addDays(firstOfMonth(s), 31));
}

function ymd(s: string): [number, number, number] {
  const [y, m, d] = s.split("-").map(Number);
  return [y, m, d];
}

function columnLabel(day: string, scale: GanttScale, first: boolean): string {
  const [y, m, d] = ymd(day);
  if (scale === "month") return first || m === 1 ? `${y}年${m}月` : `${m}月`;
  if (scale === "day" && !first && d !== 1) return String(d);
  return `${m}/${d}`;
}

/**
 * 表示する範囲と目盛りの列。タスクとマイルストーンの日付と今日を含め、前後に余白をとって目盛りの区切りにそろえる。end はその日を含む。
 * minDays(画面の幅に入る日数)より短ければ、end を目盛りの区切りごとに延ばして幅を埋める(start は動かさない)。
 */
export function ganttRange(
  tasks: Task[],
  milestones: Milestone[],
  scale: GanttScale,
  today: string,
  minDays = 0,
): GanttRange {
  const days = [
    today,
    ...tasks.flatMap((t) => [t.startDate, t.dueDate]),
    ...milestones.flatMap((m) => [m.startDate, m.dueDate]),
  ].filter((d): d is string => d !== undefined);
  const min = days.reduce((a, b) => (b < a ? b : a));
  const max = days.reduce((a, b) => (b > a ? b : a));

  let start: string;
  let end: string;
  let step: (s: string) => string;
  if (scale === "day") {
    start = addDays(min, -7);
    end = addDays(max, 7);
    step = (s) => addDays(s, 1);
  } else if (scale === "week") {
    start = mondayOf(addDays(min, -7));
    end = addDays(mondayOf(addDays(max, 7)), 6);
    step = (s) => addDays(s, 7);
  } else {
    // 前後に 1 か月ずつ
    start = firstOfMonth(addDays(firstOfMonth(min), -1));
    end = addDays(nextMonth(nextMonth(max)), -1);
    step = nextMonth;
  }

  while (diffDays(start, end) + 1 < minDays) {
    end = addDays(step(addDays(end, 1)), -1);
  }

  const columns: GanttRange["columns"] = [];
  for (let day = start; day <= end; day = step(day)) {
    columns.push({ day, label: columnLabel(day, scale, columns.length === 0) });
  }
  return { start, end, columns };
}

// 開始と期限。片方だけならその日を両方に使う
function spanOf(task: Task): [string, string] | undefined {
  const start = task.startDate ?? task.dueDate;
  const due = task.dueDate ?? task.startDate;
  return start === undefined || due === undefined ? undefined : [start, due];
}

/** バーの位置(範囲の始まりからの px)と幅。unset の位置は画面が今日の位置に決める(left・width は 0)。 */
export function barOf(
  task: Task,
  range: GanttRange,
  dayWidth: number,
): { left: number; width: number; kind: "range" | "single" | "unset" } {
  const span = spanOf(task);
  if (span === undefined) return { left: 0, width: 0, kind: "unset" };
  const [start, due] = span;
  return {
    left: diffDays(range.start, start) * dayWidth,
    width: (diffDays(start, due) + 1) * dayWidth,
    kind: task.startDate !== undefined && task.dueDate !== undefined ? "range" : "single",
  };
}

/** ドラッグした後の期間。move は両方、start・end は片方を動かし、開始が期限より後にならないよう止める。set(期間なし)は今日から動かした位置の 1 日。 */
export function dragResult(
  task: Task,
  mode: DragMode,
  deltaDays: number,
  today: string,
): { startDate: string; dueDate: string } {
  const span = spanOf(task);
  if (mode === "set" || span === undefined) {
    const day = addDays(today, deltaDays);
    return { startDate: day, dueDate: day };
  }
  const [start, due] = span;
  if (mode === "move") return { startDate: addDays(start, deltaDays), dueDate: addDays(due, deltaDays) };
  if (mode === "start") {
    const next = addDays(start, deltaDays);
    return { startDate: next > due ? due : next, dueDate: due };
  }
  const next = addDays(due, deltaDays);
  return { startDate: start, dueDate: next < start ? start : next };
}

/** マイルストーンごとの行。マイルストーンは期限の早い順(期限なしは後)で、タスクが無くても出す。最後に「マイルストーンなし」(タスクがあるときだけ)。 */
export function ganttRows(tasks: Task[], milestones: Milestone[]): { milestone: Milestone | null; tasks: Task[] }[] {
  const known = new Set(milestones.map((m) => m.id));
  const sorted = [...milestones].sort((a, b) => {
    if (a.dueDate === b.dueDate) return 0;
    if (a.dueDate === undefined) return 1;
    if (b.dueDate === undefined) return -1;
    return a.dueDate < b.dueDate ? -1 : 1;
  });
  const rows = sorted.map((milestone) => ({
    milestone: milestone as Milestone | null,
    tasks: tasks.filter((t) => t.milestoneId === milestone.id),
  }));
  const rest = tasks.filter((t) => t.milestoneId === undefined || !known.has(t.milestoneId));
  return rest.length > 0 ? [...rows, { milestone: null, tasks: rest }] : rows;
}
