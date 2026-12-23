import type { components } from "../../api/schema.gen";
import type { Member } from "../workspace/useMembers";
import { addDays, isOverdue, parseDay } from "./dates";

// プロジェクトのタスクの表示(リスト・ボード・ガント)が共有する状態と、絞り込み・グループ分け・並べ替え。
// 一覧 API は全件を返すので、ここで画面側の処理をする。見られるかなどの判定はサーバが済ませている。

type Schemas = components["schemas"];
// 一覧の 1 件。本文は持たない(本文が要る画面は 1 件の取得を使う)。
export type Task = Schemas["TaskSummary"];
// 1 件の取得で読む、本文つきのタスク。
export type TaskWithBody = Schemas["Task"];
export type Status = Schemas["Status"];
export type StatusCategory = Schemas["StatusCategory"];
export type Label = Schemas["Label"];
export type Team = Schemas["Team"];
export type Milestone = Schemas["Milestone"];
export type Property = Schemas["Property"];
export type ProjectProperty = Schemas["ProjectProperty"];

export type GroupKey = "category" | "status" | "assignee" | "label" | "milestone" | `property:${string}`;
export type SortKey = "key" | "due" | "updated" | `property:${string}`;

/** 絞り込みの条件。項目の間は「かつ」、1 つの項目の値の間は「または」。assignees は担当者(人・チーム・エージェント)の ID。 */
export type Filter = {
  statusIds?: string[];
  assignees?: string[];
  labelIds?: string[];
  milestoneIds?: (string | "none")[];
  due?: "overdue" | "this-week" | "none";
  // プロパティの ID → 当たる値(選択肢の ID・利用者の ID・真偽値など)
  properties?: Record<string, unknown[]>;
  // サブタスク(親のあるタスク)を隠す。既定(省略)は表示
  hideSubtasks?: true;
};

export type ViewState = {
  view: "list" | "board" | "gantt";
  group: GroupKey;
  sort: SortKey;
  filter: Filter;
  // ボードの列の元。"status" か単一選択のプロパティの ID
  board: "status" | string;
  scale: "day" | "week" | "month";
};

/** URL の search に書く形。既定の値は省く。 */
export type TaskViewSearch = Partial<ViewState>;

/** properties はプロジェクトで選んだもの(visibleProperties の結果)。today はローカルの今日。 */
export type ViewContext = {
  statuses: Status[];
  members: Member[];
  teams: Team[];
  labels: Label[];
  milestones: Milestone[];
  properties: Property[];
  today: string;
};

export type TaskGroup = {
  key: string;
  label: string;
  category?: StatusCategory;
  color?: string;
  tasks: Task[];
  collapsedByDefault: boolean;
};

export const defaultViewState: ViewState = {
  view: "list",
  group: "category",
  sort: "key",
  filter: {},
  board: "status",
  scale: "week",
};

const views = ["list", "board", "gantt"] as const;
const scales = ["day", "week", "month"] as const;
const dues = ["overdue", "this-week", "none"] as const;
const fixedGroups = ["category", "status", "assignee", "label", "milestone"] as const;
const fixedSorts = ["key", "due", "updated"] as const;

const PROPERTY = "property:";

function oneOf<T extends string>(list: readonly T[], v: unknown): T | undefined {
  return list.find((x) => x === v);
}

function isPropertyKey(v: unknown): v is `property:${string}` {
  return typeof v === "string" && v.startsWith(PROPERTY) && v.length > PROPERTY.length;
}

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function strings(v: unknown): string[] | undefined {
  if (!Array.isArray(v)) return undefined;
  const list = v.filter((x): x is string => typeof x === "string");
  return list.length > 0 ? list : undefined;
}

function parseFilter(raw: unknown): Filter {
  let value = raw;
  if (typeof raw === "string") {
    try {
      value = JSON.parse(raw);
    } catch {
      return {};
    }
  }
  if (!isRecord(value)) return {};
  const filter: Filter = {};
  for (const name of ["statusIds", "assignees", "labelIds", "milestoneIds"] as const) {
    const list = strings(value[name]);
    if (list) filter[name] = list;
  }
  const due = oneOf(dues, value.due);
  if (due) filter.due = due;
  if (value.hideSubtasks === true) filter.hideSubtasks = true;
  if (isRecord(value.properties)) {
    const properties = Object.fromEntries(
      Object.entries(value.properties).filter(
        (e): e is [string, unknown[]] => Array.isArray(e[1]) && e[1].length > 0,
      ),
    );
    if (Object.keys(properties).length > 0) filter.properties = properties;
  }
  return filter;
}

/** URL の search から表示の状態を読む。不正な値は既定に戻す(プロパティの有無は applyView が確かめる)。 */
export function parseViewState(search: Record<string, unknown>): ViewState {
  const group = oneOf(fixedGroups, search.group) ?? (isPropertyKey(search.group) ? search.group : undefined);
  const sort = oneOf(fixedSorts, search.sort) ?? (isPropertyKey(search.sort) ? search.sort : undefined);
  return {
    view: oneOf(views, search.view) ?? defaultViewState.view,
    group: group ?? defaultViewState.group,
    sort: sort ?? defaultViewState.sort,
    filter: parseFilter(search.filter),
    board: typeof search.board === "string" && search.board !== "" ? search.board : defaultViewState.board,
    scale: oneOf(scales, search.scale) ?? defaultViewState.scale,
  };
}

/** 表示の状態を URL の search にする。既定の値と空の絞り込みは省く。 */
export function viewSearch(state: ViewState): TaskViewSearch {
  const search: TaskViewSearch = {};
  if (state.view !== defaultViewState.view) search.view = state.view;
  if (state.group !== defaultViewState.group) search.group = state.group;
  if (state.sort !== defaultViewState.sort) search.sort = state.sort;
  if (Object.keys(state.filter).length > 0) search.filter = state.filter;
  if (state.board !== defaultViewState.board) search.board = state.board;
  if (state.scale !== defaultViewState.scale) search.scale = state.scale;
  return search;
}

/** プロジェクトで使うプロパティ: 選んだ共通の定義と専用の定義で、アーカイブしていないもの。並びは API の順(共通 → 専用)。 */
export function visibleProperties(projectProperties: ProjectProperty[]): Property[] {
  return projectProperties
    .filter((p) => (p.selected || p.property.projectOnly) && !p.property.archived)
    .map((p) => p.property);
}

/** 選択肢の ID の表示。アーカイブした・見つからない選択肢は「削除された選択肢」。 */
export function optionLabel(
  property: Property,
  value: unknown,
): { label: string; color?: string; deleted: boolean } {
  const option = property.options.find((o) => o.id === value);
  if (option === undefined || option.archived) {
    return { label: "削除された選択肢", deleted: true };
  }
  return { label: option.name, color: option.color, deleted: false };
}

export const categories: { key: StatusCategory; label: string }[] = [
  { key: "backlog", label: "Backlog" },
  { key: "not_started", label: "ToDo" },
  { key: "in_progress", label: "In Progress" },
  { key: "on_hold", label: "On Hold" },
  { key: "in_review", label: "In Review" },
  { key: "done", label: "Done" },
  { key: "canceled", label: "Cancel" },
];

const finished = (c: StatusCategory | undefined) => c === "done" || c === "canceled";

const groupableTypes = new Set<Property["type"]>(["single_select", "multi_select", "person", "checkbox"]);
const sortableTypes = new Set<Property["type"]>(["number", "date", "text", "url", "single_select", "checkbox"]);

export type Choice<K> = { key: K; label: string };

/** グループ分けに使える項目(メニューの並び)。プロパティはプロジェクトで選んだ、まとめられる型のものだけ。 */
export function groupChoices(properties: Property[]): Choice<GroupKey>[] {
  return [
    { key: "category", label: "ステータス分類" },
    { key: "status", label: "ステータス" },
    { key: "assignee", label: "担当者" },
    { key: "label", label: "ラベル" },
    { key: "milestone", label: "マイルストーン" },
    ...properties
      .filter((p) => groupableTypes.has(p.type))
      .map((p) => ({ key: `${PROPERTY}${p.id}` as const, label: p.name })),
  ];
}

/** 並べ替えに使える項目(メニューの並び)。 */
export function sortChoices(properties: Property[]): Choice<SortKey>[] {
  return [
    { key: "key", label: "番号" },
    { key: "due", label: "期限" },
    { key: "updated", label: "最終更新" },
    ...properties
      .filter((p) => sortableTypes.has(p.type))
      .map((p) => ({ key: `${PROPERTY}${p.id}` as const, label: p.name })),
  ];
}

/** 使えない指定(選んでいないプロパティなど)は既定に戻した、実際に効くグループ分け。 */
export function effectiveGroup(group: GroupKey, properties: Property[]): GroupKey {
  return groupChoices(properties).some((c) => c.key === group) ? group : defaultViewState.group;
}

/** 実際に効く並べ替え。 */
export function effectiveSort(sort: SortKey, properties: Property[]): SortKey {
  return sortChoices(properties).some((c) => c.key === sort) ? sort : defaultViewState.sort;
}

function valueOf(task: Task, propertyId: string): unknown {
  return task.properties.find((v) => v.propertyId === propertyId)?.value ?? null;
}

// ---- 絞り込み ----

function thisWeek(today: string): [string, string] {
  // 月曜始まり(ガントの週の目盛りと同じ)
  const monday = addDays(today, -((parseDay(today).getDay() + 6) % 7));
  return [monday, addDays(monday, 6)];
}

function matches(task: Task, filter: Filter, ctx: ViewContext, props: Map<string, Property>, category: StatusCategory | undefined): boolean {
  const { statusIds, assignees, labelIds, milestoneIds, due, properties } = filter;
  if (filter.hideSubtasks && task.parentId !== undefined) return false;
  if (statusIds?.length && !statusIds.includes(task.statusId)) return false;
  if (assignees?.length && !task.assignees.some((a) => assignees.includes(a.id))) return false;
  if (labelIds?.length && !task.labelIds.some((id) => labelIds.includes(id))) return false;
  if (milestoneIds?.length && !milestoneIds.includes(task.milestoneId ?? "none")) return false;
  if (due === "overdue" && !(isOverdue(task.dueDate, ctx.today) && !finished(category))) return false;
  if (due === "none" && task.dueDate !== undefined) return false;
  if (due === "this-week") {
    const [from, to] = thisWeek(ctx.today);
    if (task.dueDate === undefined || task.dueDate < from || task.dueDate > to) return false;
  }
  for (const [propertyId, values] of Object.entries(properties ?? {})) {
    // プロジェクトで選んでいないプロパティの条件は無視する
    const property = props.get(propertyId);
    if (property === undefined || values.length === 0) continue;
    // チェックボックスは値なしを「いいえ」として扱う(グループ分け・並べ替えと同じ)
    const v = property.type === "checkbox" ? valueOf(task, propertyId) === true : valueOf(task, propertyId);
    const hit = Array.isArray(v) ? v.some((x) => values.includes(x)) : values.includes(v);
    if (!hit) return false;
  }
  return true;
}

// ---- 並べ替え ----

function keyNumber(key: string): number {
  return Number(key.slice(key.lastIndexOf("-") + 1));
}

export function compareKey(a: Task, b: Task): number {
  return keyNumber(a.key) - keyNumber(b.key) || a.key.localeCompare(b.key);
}

// 値なし(null)は最後
function compareNullable(a: number | string | null, b: number | string | null): number {
  if (a === null || b === null) return a === b ? 0 : a === null ? 1 : -1;
  if (typeof a === "number" && typeof b === "number") return a - b;
  return String(a).localeCompare(String(b), "ja");
}

function sortValue(task: Task, property: Property): number | string | null {
  const v = valueOf(task, property.id);
  switch (property.type) {
    case "number":
      return typeof v === "number" ? v : null;
    case "date":
    case "text":
    case "url":
      return typeof v === "string" && v !== "" ? v : null;
    case "single_select": {
      const i = property.options.findIndex((o) => o.id === v);
      return i >= 0 ? i : null;
    }
    case "checkbox":
      return v === true ? 0 : 1;
    default:
      return null;
  }
}

function comparator(sort: SortKey, props: Map<string, Property>): (a: Task, b: Task) => number {
  if (sort === "due") {
    return (a, b) => compareNullable(a.dueDate ?? null, b.dueDate ?? null) || compareKey(a, b);
  }
  if (sort === "updated") {
    // 新しい順。小数の桁が可変の時刻を文字列で比べると逆になるので、時刻として比べる
    return (a, b) => Date.parse(b.updatedAt) - Date.parse(a.updatedAt) || compareKey(a, b);
  }
  if (isPropertyKey(sort)) {
    const property = props.get(sort.slice(PROPERTY.length));
    if (property) {
      return (a, b) => compareNullable(sortValue(a, property), sortValue(b, property)) || compareKey(a, b);
    }
  }
  return compareKey;
}

// ---- グループ分け ----

type Bucket = Omit<TaskGroup, "tasks">;

// buckets: 並びの決まったグループ。unknown: buckets に無い値(削除された選択肢など)。省くとその値は捨てる。
// missing: 値が無い(捨てた結果も含む)タスク。keysOf: タスクが入るグループのキー(複数なら複数のグループに出る)
type Grouping = {
  buckets: Bucket[];
  unknown?: Bucket;
  missing?: Bucket;
  keysOf: (task: Task) => string[];
};

const bucket = (key: string, label: string, extra: Partial<Bucket> = {}): Bucket => ({
  key,
  label,
  collapsedByDefault: false,
  ...extra,
});

function grouping(group: GroupKey, ctx: ViewContext, props: Map<string, Property>, statusOf: Map<string, Status>): Grouping {
  switch (group) {
    case "category":
      return {
        buckets: categories.map((c) =>
          bucket(c.key, c.label, { category: c.key, collapsedByDefault: finished(c.key) }),
        ),
        // 知らないステータス(取り直す前に作られたもの)は ToDo に入れて、一覧から消さない
        keysOf: (t) => [statusOf.get(t.statusId)?.category ?? "not_started"],
      };
    case "status":
      return {
        buckets: [...ctx.statuses]
          .sort((a, b) => a.position - b.position)
          .map((s) =>
            bucket(s.id, s.name, { category: s.category, color: s.color, collapsedByDefault: finished(s.category) }),
          ),
        unknown: bucket("unknown", "不明なステータス"),
        keysOf: (t) => [t.statusId],
      };
    case "assignee":
      return {
        buckets: [
          ...ctx.members.map((m) => bucket(m.principal.id, m.displayName)),
          ...ctx.teams.map((team) => bucket(team.id, team.name)),
        ],
        unknown: bucket("unknown", "不明な担当者"),
        missing: bucket("none", "未割り当て"),
        keysOf: (t) => t.assignees.map((a) => a.id),
      };
    case "label":
      return {
        buckets: ctx.labels.map((l) => bucket(l.id, l.name, { color: l.color })),
        missing: bucket("none", "ラベルなし"),
        keysOf: (t) => t.labelIds,
      };
    case "milestone":
      return {
        buckets: ctx.milestones.map((m) => bucket(m.id, m.name)),
        missing: bucket("none", "マイルストーンなし"),
        keysOf: (t) => (t.milestoneId ? [t.milestoneId] : []),
      };
  }
  // effectiveGroup を通しているので、ここに来るのは選んだ・まとめられる型のプロパティだけ
  const property = props.get(group.slice(PROPERTY.length)) as Property;
  const missing = bucket("none", "未設定");
  switch (property.type) {
    case "checkbox":
      return {
        buckets: [bucket("true", "はい"), bucket("false", "いいえ")],
        keysOf: (t) => [valueOf(t, property.id) === true ? "true" : "false"],
      };
    case "person":
      return {
        buckets: ctx.members
          .filter((m) => m.principal.kind === "user")
          .map((m) => bucket(m.principal.id, m.displayName)),
        unknown: bucket("unknown", "不明なメンバー"),
        missing,
        keysOf: (t) => strings(valueOf(t, property.id)) ?? [],
      };
    default: {
      // single_select / multi_select
      const v = (t: Task) => valueOf(t, property.id);
      return {
        buckets: property.options
          .filter((o) => !o.archived)
          .map((o) => bucket(o.id, o.name, { color: o.color })),
        unknown: bucket("deleted", "削除された選択肢"),
        missing,
        keysOf: (t) => (typeof v(t) === "string" ? [v(t) as string] : (strings(v(t)) ?? [])),
      };
    }
  }
}

/** 絞り込み → 並べ替え → グループ分けをして、空でないグループを並びの順に返す。子タスクも親と同じ一覧に平らに出す(API と同じ)。 */
export function applyView(tasks: Task[], ctx: ViewContext, state: ViewState): TaskGroup[] {
  const props = new Map(ctx.properties.map((p) => [p.id, p]));
  const statusOf = new Map(ctx.statuses.map((s) => [s.id, s]));
  const visible = tasks
    .filter((t) => matches(t, state.filter, ctx, props, statusOf.get(t.statusId)?.category))
    .sort(comparator(effectiveSort(state.sort, ctx.properties), props));

  const g = grouping(effectiveGroup(state.group, ctx.properties), ctx, props, statusOf);
  const order = [...g.buckets, g.unknown, g.missing].filter((b): b is Bucket => b !== undefined);
  const known = new Set(g.buckets.map((b) => b.key));
  const byKey = new Map<string, Task[]>(order.map((b) => [b.key, []]));

  for (const task of visible) {
    const keys = new Set<string>();
    for (const k of g.keysOf(task)) {
      if (known.has(k)) keys.add(k);
      else if (g.unknown) keys.add(g.unknown.key);
    }
    if (keys.size === 0 && g.missing) keys.add(g.missing.key);
    for (const k of keys) byKey.get(k)?.push(task);
  }

  return order
    .map((b) => ({ ...b, tasks: byKey.get(b.key) ?? [] }))
    .filter((group) => group.tasks.length > 0);
}
