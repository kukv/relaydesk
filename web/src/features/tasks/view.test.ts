import { describe, expect, it } from "vitest";
import {
  sampleLabels,
  sampleMembers,
  sampleMilestones,
  sampleProperties,
  sampleStatuses,
  sampleTasks,
  sampleTeams,
} from "../../testing/samples";
import {
  applyView,
  categories,
  defaultViewState,
  optionLabel,
  parseViewState,
  viewSearch,
  visibleProperties,
  type Task,
  type ViewContext,
  type ViewState,
} from "./view";

const [priority, estimate, archivedProperty] = sampleProperties;
const [high, middle, , onHold] = priority.options;
const [backlog, todo, doing, , review, done, cancel] = sampleStatuses;
const [hanako, ichiro] = sampleMembers.map((m) => m.principal);
const [frontend] = sampleTeams;

// 選んだプロパティは「優先度」と「見積もり」
const ctx: ViewContext = {
  statuses: sampleStatuses,
  members: sampleMembers,
  teams: sampleTeams,
  labels: sampleLabels,
  milestones: sampleMilestones,
  properties: [priority, estimate],
  today: "2026-12-12",
};

let seq = 0;
function task(fields: Partial<Task>): Task {
  seq += 1;
  return {
    ...sampleTasks[0],
    id: `task-${seq}`,
    key: `WEB-${seq}`,
    title: `タスク ${seq}`,
    statusId: todo.id,
    startDate: undefined,
    dueDate: undefined,
    labelIds: [],
    assignees: [],
    milestoneId: undefined,
    parentId: undefined,
    properties: [],
    ...fields,
  };
}

function view(patch: Partial<ViewState>): ViewState {
  return { ...defaultViewState, ...patch };
}

const keysOf = (tasks: Task[]) => tasks.map((t) => t.key);

describe("applyView のグループ分け", () => {
  it("分類のグループは Backlog → ToDo → In Progress → On Hold → In Review → Done → Cancel の順で、完了とキャンセルは最初は折りたたむ", () => {
    const tasks = [
      task({ statusId: cancel.id }),
      task({ statusId: done.id }),
      task({ statusId: review.id }),
      task({ statusId: doing.id }),
      task({ statusId: backlog.id }),
    ];
    const groups = applyView(tasks, ctx, view({ group: "category" }));
    expect(categories.map((c) => [c.key, c.label])).toEqual([
      ["backlog", "Backlog"],
      ["not_started", "ToDo"],
      ["in_progress", "In Progress"],
      ["on_hold", "On Hold"],
      ["in_review", "In Review"],
      ["done", "Done"],
      ["canceled", "Cancel"],
    ]);
    expect(groups.map((g) => [g.label, g.category, g.collapsedByDefault])).toEqual([
      ["Backlog", "backlog", false],
      ["In Progress", "in_progress", false],
      ["In Review", "in_review", false],
      ["Done", "done", true],
      ["Cancel", "canceled", true],
    ]);
  });

  it("担当者でのグループは、チームの担当をチーム名で、担当なしを「未割り当て」でまとめる", () => {
    const a = task({ assignees: [{ kind: "team", id: frontend.id }] });
    const b = task({ assignees: [] });
    const c = task({ assignees: [{ kind: "user", id: hanako.id }] });
    const groups = applyView([a, b, c], ctx, view({ group: "assignee" }));
    expect(groups.map((g) => [g.label, keysOf(g.tasks)])).toEqual([
      ["佐藤 花子", [c.key]],
      ["フロントエンド", [a.key]],
      ["未割り当て", [b.key]],
    ]);
  });

  it("複数の担当者を持つタスクは、それぞれの担当者のグループに出る", () => {
    const a = task({
      assignees: [
        { kind: "user", id: hanako.id },
        { kind: "user", id: ichiro.id },
      ],
    });
    const groups = applyView([a], ctx, view({ group: "assignee" }));
    expect(groups.map((g) => [g.label, keysOf(g.tasks)])).toEqual([
      ["佐藤 花子", [a.key]],
      ["鈴木 一郎", [a.key]],
    ]);
  });

  it("単一選択のプロパティでのグループは選択肢の順で、アーカイブした選択肢は「削除された選択肢」、値なしは「未設定」にまとめる", () => {
    const a = task({ properties: [{ propertyId: priority.id, value: middle.id }] });
    const b = task({ properties: [{ propertyId: priority.id, value: onHold.id }] });
    const c = task({ properties: [] });
    const d = task({ properties: [{ propertyId: priority.id, value: high.id }] });
    const groups = applyView([a, b, c, d], ctx, view({ group: `property:${priority.id}` }));
    expect(groups.map((g) => [g.label, keysOf(g.tasks)])).toEqual([
      ["高", [d.key]],
      ["中", [a.key]],
      ["削除された選択肢", [b.key]],
      ["未設定", [c.key]],
    ]);
  });

  it("プロジェクトで選んでいないプロパティでのグループの指定は無視して、分類でまとめる", () => {
    const a = task({ statusId: doing.id });
    const groups = applyView([a], ctx, view({ group: `property:${archivedProperty.id}` }));
    expect(groups.map((g) => g.label)).toEqual(["In Progress"]);
  });

  it("子タスクも親と同じ一覧に平らに出る", () => {
    const parent = task({ statusId: doing.id });
    const child = task({ statusId: doing.id, parentId: parent.id });
    const groups = applyView([parent, child], ctx, view({}));
    expect(groups.map((g) => keysOf(g.tasks))).toEqual([[parent.key, child.key]]);
  });

  it("hideSubtasks のときは親だけ残る", () => {
    const parent = task({ statusId: doing.id });
    const child = task({ statusId: doing.id, parentId: parent.id });
    const groups = applyView([parent, child], ctx, view({ filter: { hideSubtasks: true } }));
    expect(groups.map((g) => keysOf(g.tasks))).toEqual([[parent.key]]);
  });

  it("URL に hideSubtasks が無ければ立てない(子は表示される)", () => {
    expect(parseViewState({ filter: '{"statusIds":["s1"]}' }).filter.hideSubtasks).toBeUndefined();
    expect(parseViewState({ filter: '{"hideSubtasks":true}' }).filter.hideSubtasks).toBe(true);
    expect(parseViewState({ filter: '{"hideSubtasks":false}' }).filter.hideSubtasks).toBeUndefined();
  });
});

describe("applyView の並べ替え", () => {
  it("番号順はキーの番号を数として比べる(WEB-10 は WEB-2 の後)", () => {
    const tasks = [task({ key: "WEB-10" }), task({ key: "WEB-2" }), task({ key: "WEB-1" })];
    const [group] = applyView(tasks, ctx, view({ sort: "key" }));
    expect(keysOf(group.tasks)).toEqual(["WEB-1", "WEB-2", "WEB-10"]);
  });

  it("期限順は期限なしを最後にする", () => {
    const none = task({ dueDate: undefined });
    const late = task({ dueDate: "2026-12-24" });
    const early = task({ dueDate: "2026-12-05" });
    const [group] = applyView([none, late, early], ctx, view({ sort: "due" }));
    expect(keysOf(group.tasks)).toEqual([early.key, late.key, none.key]);
  });

  it("最終更新は時刻として新しい順(小数の桁が違っても逆にならない)", () => {
    // 文字列で比べると "…10:00:00Z" が "…10:00:00.5Z" より後(新しい)になる
    const older = task({ updatedAt: "2026-12-11T10:00:00Z" });
    const newer = task({ updatedAt: "2026-12-11T10:00:00.5Z" });
    const [group] = applyView([older, newer], ctx, view({ sort: "updated" }));
    expect(keysOf(group.tasks)).toEqual([newer.key, older.key]);
  });

  it("数値のプロパティで並べ、値なしを最後にする", () => {
    const none = task({});
    const big = task({ properties: [{ propertyId: estimate.id, value: 8 }] });
    const small = task({ properties: [{ propertyId: estimate.id, value: 2 }] });
    const [group] = applyView([none, big, small], ctx, view({ sort: `property:${estimate.id}` }));
    expect(keysOf(group.tasks)).toEqual([small.key, big.key, none.key]);
  });

  it("プロジェクトで選んでいないプロパティでの並べ替えの指定は無視して、番号順にする", () => {
    const b = task({ key: "WEB-20", properties: [{ propertyId: archivedProperty.id, value: "a" }] });
    const a = task({ key: "WEB-3", properties: [{ propertyId: archivedProperty.id, value: "b" }] });
    const [group] = applyView([b, a], ctx, view({ sort: `property:${archivedProperty.id}` }));
    expect(keysOf(group.tasks)).toEqual(["WEB-3", "WEB-20"]);
  });
});

describe("applyView の絞り込み", () => {
  it("単一選択のプロパティの値で絞れる", () => {
    const a = task({ properties: [{ propertyId: priority.id, value: high.id }] });
    const b = task({ properties: [{ propertyId: priority.id, value: middle.id }] });
    const c = task({});
    const groups = applyView([a, b, c], ctx, view({ filter: { properties: { [priority.id]: [high.id] } } }));
    expect(groups.flatMap((g) => keysOf(g.tasks))).toEqual([a.key]);
  });

  it("チェックボックスの「いいえ」は値の無いタスクにも当たる(グループ分けと同じ扱い)", () => {
    const flag = { ...estimate, id: "flag", name: "要確認", type: "checkbox" as const };
    const withFlag = { ...ctx, properties: [...ctx.properties, flag] };
    const on = task({ properties: [{ propertyId: flag.id, value: true }] });
    const off = task({ properties: [{ propertyId: flag.id, value: false }] });
    const unset = task({});
    const groups = applyView([on, off, unset], withFlag, view({ filter: { properties: { [flag.id]: [false] } } }));
    expect(groups.flatMap((g) => keysOf(g.tasks))).toEqual([off.key, unset.key]);
  });

  it("プロジェクトで選んでいないプロパティでの絞り込みは無視する", () => {
    const a = task({});
    const groups = applyView([a], ctx, view({ filter: { properties: { [archivedProperty.id]: ["x"] } } }));
    expect(groups.flatMap((g) => keysOf(g.tasks))).toEqual([a.key]);
  });

  it("マイルストーンの none はマイルストーンの無いタスクに当たる", () => {
    const a = task({ milestoneId: sampleMilestones[0].id });
    const b = task({});
    const groups = applyView([a, b], ctx, view({ filter: { milestoneIds: ["none"] } }));
    expect(groups.flatMap((g) => keysOf(g.tasks))).toEqual([b.key]);
  });

  it("期限切れはローカルの今日より前の期限で、完了・キャンセルのタスクを含めない", () => {
    const overdue = task({ dueDate: "2026-12-11" });
    const today = task({ dueDate: "2026-12-12" });
    const finished = task({ dueDate: "2026-12-01", statusId: done.id });
    const groups = applyView([overdue, today, finished], ctx, view({ filter: { due: "overdue" } }));
    expect(groups.flatMap((g) => keysOf(g.tasks))).toEqual([overdue.key]);
  });

  it("今週は今日を含む月曜〜日曜の期限に当たる", () => {
    // 2026-12-12 は土曜。今週は 12/7(月)〜12/13(日)
    const monday = task({ dueDate: "2026-12-07" });
    const sunday = task({ dueDate: "2026-12-13" });
    const nextMonday = task({ dueDate: "2026-12-14" });
    const lastSunday = task({ dueDate: "2026-12-06" });
    const groups = applyView([monday, sunday, nextMonday, lastSunday], ctx, view({ filter: { due: "this-week" } }));
    expect(groups.flatMap((g) => keysOf(g.tasks))).toEqual([monday.key, sunday.key]);
  });
});

describe("プロパティの定義と選択肢", () => {
  it("visibleProperties はプロジェクトで選んだ共通の定義と専用の定義を返し、アーカイブしたものを除く", () => {
    const own = { ...estimate, id: "own", projectOnly: true };
    const archivedOwn = { ...estimate, id: "own-archived", projectOnly: true, archived: true };
    const result = visibleProperties([
      { property: priority, selected: true },
      { property: estimate, selected: false },
      { property: archivedProperty, selected: true },
      { property: own, selected: false },
      { property: archivedOwn, selected: false },
    ]);
    expect(result.map((p) => p.id)).toEqual([priority.id, own.id]);
  });

  it("optionLabel はアーカイブした選択肢と見つからない選択肢を「削除された選択肢」にする", () => {
    expect(optionLabel(priority, high.id)).toEqual({ label: "高", color: high.color, deleted: false });
    expect(optionLabel(priority, onHold.id)).toEqual({ label: "削除された選択肢", deleted: true });
    expect(optionLabel(priority, "unknown")).toEqual({ label: "削除された選択肢", deleted: true });
  });
});

describe("parseViewState と viewSearch", () => {
  it("不正な値は既定に戻す", () => {
    expect(parseViewState({ view: "x" }).view).toBe("list");
    expect(
      parseViewState({ group: "owner", sort: 3, board: "", scale: "year", filter: "{not json" }),
    ).toEqual(defaultViewState);
  });

  it("filter は JSON の文字列でもオブジェクトでも読み、知らない値を捨てる", () => {
    const filter = { statusIds: ["s1"], due: "soon", properties: { p1: ["o1"], p2: "o2" } };
    expect(parseViewState({ filter: JSON.stringify(filter) }).filter).toEqual({
      statusIds: ["s1"],
      properties: { p1: ["o1"] },
    });
    expect(parseViewState({ filter }).filter).toEqual({ statusIds: ["s1"], properties: { p1: ["o1"] } });
  });

  it("viewSearch は既定の値を省き、parseViewState で同じ状態に戻る", () => {
    expect(viewSearch(defaultViewState)).toEqual({});
    const state: ViewState = {
      view: "board",
      group: `property:${priority.id}`,
      sort: "due",
      filter: { assignees: [hanako.id], milestoneIds: ["none"], due: "overdue" },
      board: priority.id,
      scale: "month",
    };
    expect(parseViewState(viewSearch(state))).toEqual(state);
  });
});
