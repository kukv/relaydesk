import { describe, expect, it } from "vitest";
import { ApiError } from "../../api/client";
import { fakeApi } from "../../testing/fakeApi";
import { sampleTasks } from "../../testing/samples";
import {
  allHaveAssignee,
  assigneeToggleAction,
  bulkFailedMessage,
  deletionWaves,
  dueDateAction,
  labelToggleAction,
  runBulk,
  runLimited,
  statusAction,
  type BulkAction,
} from "./bulk";
import type { Task } from "./view";

const mk = (id: string, over: Partial<Task> = {}): Task => ({
  ...(sampleTasks[0] as Task),
  id,
  parentId: undefined,
  labelIds: [],
  assignees: [],
  dueDate: undefined,
  statusId: "s0",
  ...over,
});

const patchFor = (action: BulkAction, task: Task) => {
  if (action.kind !== "update") throw new Error("update ではない");
  return action.patchFor(task);
};

describe("statusAction", () => {
  it("すでにそのステータスのタスクは送らない", () => {
    const a = statusAction("s1");
    expect(patchFor(a, mk("a"))).toEqual({ statusId: "s1" });
    expect(patchFor(a, mk("b", { statusId: "s1" }))).toBeNull();
  });
});

describe("labelToggleAction", () => {
  it("持っていないものに付ける", () => {
    const a = mk("a");
    const b = mk("b", { labelIds: ["L"] });
    const action = labelToggleAction("L", [a, b]);
    expect(patchFor(action, a)).toEqual({ labelIds: ["L"] });
    expect(patchFor(action, b)).toBeNull();
  });

  it("全件が持っていれば外す", () => {
    const a = mk("a", { labelIds: ["L", "M"] });
    const b = mk("b", { labelIds: ["L"] });
    const action = labelToggleAction("L", [a, b]);
    expect(patchFor(action, a)).toEqual({ labelIds: ["M"] });
    expect(patchFor(action, b)).toEqual({ labelIds: [] });
  });
});

describe("deletionWaves", () => {
  const ids = (waves: Task[][]) => waves.map((w) => w.map((t) => t.id).sort());

  it("子から順の段に分ける", () => {
    const p = mk("P");
    const c = mk("C", { parentId: "P" });
    const g = mk("G", { parentId: "C" });
    const x = mk("X");
    expect(ids(deletionWaves([p, c, g, x]))).toEqual([["G", "X"], ["C"], ["P"]]);
  });

  it("選んでいない親を持つ子は最初の段", () => {
    const c = mk("C", { parentId: "NOT_SELECTED" });
    expect(ids(deletionWaves([c]))).toEqual([["C"]]);
  });
});

describe("runLimited", () => {
  it("同時に走る数を limit までにして全件呼ぶ", async () => {
    let running = 0;
    let max = 0;
    const called: number[] = [];
    await runLimited(Array.from({ length: 12 }, (_, i) => i), 5, async (i) => {
      running++;
      max = Math.max(max, running);
      await new Promise((r) => setTimeout(r, 5));
      called.push(i);
      running--;
    });
    expect(max).toBe(5);
    expect(called).toHaveLength(12);
  });
});

const PATCH = "/api/workspaces/{workspaceId}/tasks/{taskId}";
const idOf = (init: unknown) => (init as { params: { path: { taskId: string } } }).params.path.taskId;

describe("runBulk", () => {
  it("失敗したタスクを集め、patchFor が null のタスクは送らない", async () => {
    const patched: string[] = [];
    const api = fakeApi({
      PATCH: {
        [PATCH]: (init) => {
          const id = idOf(init);
          patched.push(id);
          if (id === "b") throw new ApiError(409, "conflict", "conflict");
          return { data: {} };
        },
      },
    });
    const [a, b, c] = [mk("a"), mk("b"), mk("c", { statusId: "s1" })];
    const result = await runBulk(api, "w1", [a, b, c], statusAction("s1"));
    expect(result.total).toBe(3);
    expect(result.failed.map((f) => f.task.id)).toEqual(["b"]);
    expect(patched.sort()).toEqual(["a", "b"]);
  });

  it("削除は子の DELETE が親より先に終わる", async () => {
    const done: string[] = [];
    const api = fakeApi({
      DELETE: {
        [PATCH]: async (init) => {
          const id = idOf(init);
          // 親が先に走り出していれば子より早く終わるように、親は待たない
          if (id === "C") await new Promise((r) => setTimeout(r, 10));
          done.push(id);
          return {};
        },
      },
    });
    const result = await runBulk(api, "w1", [mk("P"), mk("C", { parentId: "P" })], { kind: "delete" });
    expect(result.failed).toEqual([]);
    expect(done).toEqual(["C", "P"]);
  });
});

describe("bulkFailedMessage", () => {
  const fail = (error: unknown) => ({ task: mk("a"), error });
  const update = statusAction("s1");
  const del: BulkAction = { kind: "delete" };

  it("失敗が無ければ null", () => {
    expect(bulkFailedMessage(update, { total: 3, failed: [] })).toBeNull();
  });

  it("変更の失敗", () => {
    expect(bulkFailedMessage(update, { total: 3, failed: [fail(new Error("x"))] })).toBe(
      "3 件中 1 件を変えられませんでした",
    );
  });

  it("削除の失敗は 409 のときだけ理由を添える", () => {
    expect(bulkFailedMessage(del, { total: 3, failed: [fail(new ApiError(409, "conflict", "c"))] })).toBe(
      "3 件中 1 件を削除できませんでした(子タスクのあるタスクは削除できません)",
    );
    expect(bulkFailedMessage(del, { total: 3, failed: [fail(new Error("x"))] })).toBe(
      "3 件中 1 件を削除できませんでした",
    );
  });
});

describe("assigneeToggleAction", () => {
  const hanako = { kind: "user" as const, id: "u1" };
  const team = { kind: "team" as const, id: "t1" };
  it("持っていないものに付け、持っているものは送らない", () => {
    const a = mk("a");
    const b = mk("b", { assignees: [hanako] });
    const act = assigneeToggleAction(hanako, [a, b]);
    expect(patchFor(act, a)).toEqual({ assignees: [hanako] });
    expect(patchFor(act, b)).toBeNull();
  });
  it("全件が持っていれば外し、他の担当者は残す", () => {
    const a = mk("a", { assignees: [team, hanako] });
    const b = mk("b", { assignees: [hanako] });
    const act = assigneeToggleAction(hanako, [a, b]);
    expect(patchFor(act, a)).toEqual({ assignees: [team] });
    expect(patchFor(act, b)).toEqual({ assignees: [] });
  });
  it("allHaveAssignee は全件が持つときだけ true", () => {
    expect(allHaveAssignee("u1", [mk("a", { assignees: [hanako] })])).toBe(true);
    expect(allHaveAssignee("u1", [mk("a", { assignees: [hanako] }), mk("b")])).toBe(false);
  });
});

describe("dueDateAction", () => {
  it("違う期限のタスクだけ揃える", () => {
    const act = dueDateAction("2026-12-31");
    expect(patchFor(act, mk("a", { dueDate: "2026-12-01" }))).toEqual({ dueDate: "2026-12-31" });
    expect(patchFor(act, mk("b"))).toEqual({ dueDate: "2026-12-31" });
    expect(patchFor(act, mk("c", { dueDate: "2026-12-31" }))).toBeNull();
  });
  it("消すときは期限のあるタスクだけ null を送る", () => {
    const act = dueDateAction(null);
    expect(patchFor(act, mk("a", { dueDate: "2026-12-01" }))).toEqual({ dueDate: null });
    expect(patchFor(act, mk("b"))).toBeNull();
  });
});
