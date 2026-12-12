import { ApiError, type Api } from "../../api/client";
import type { TaskUpdateInput } from "./useTasks";
import type { Task } from "./view";

// プロジェクトの一覧で選んだタスクへの一括操作。サーバに一括の API は無いので、タスクごとの PATCH / DELETE を並べて呼ぶ。

const CONCURRENCY = 5;

export type BulkAction =
  | { kind: "update"; patchFor: (task: Task) => TaskUpdateInput | null } // null はそのタスクを送らない
  | { kind: "delete" };

export type BulkResult = { total: number; failed: { task: Task; error: unknown }[] };

export function statusAction(statusId: string): BulkAction {
  return {
    kind: "update",
    patchFor: (task) => (task.statusId === statusId ? null : { statusId }),
  };
}

export function allHaveLabel(labelId: string, tasks: Task[]): boolean {
  return tasks.every((t) => t.labelIds.includes(labelId));
}

// 選んだ全件がそのラベルを持っていれば外す、そうでなければ持っていないものに付ける
export function labelToggleAction(labelId: string, tasks: Task[]): BulkAction {
  const remove = allHaveLabel(labelId, tasks);
  return {
    kind: "update",
    patchFor: (task) => {
      const has = task.labelIds.includes(labelId);
      if (remove) return { labelIds: task.labelIds.filter((id) => id !== labelId) };
      return has ? null : { labelIds: [...task.labelIds, labelId] };
    },
  };
}

export function allHaveAssignee(assigneeId: string, tasks: Task[]): boolean {
  return tasks.every((t) => t.assignees.some((a) => a.id === assigneeId));
}

// 選んだ全件がその担当者を持っていれば外す、そうでなければ持っていないものに足す
export function assigneeToggleAction(assignee: Task["assignees"][number], tasks: Task[]): BulkAction {
  const remove = allHaveAssignee(assignee.id, tasks);
  return {
    kind: "update",
    patchFor: (task) => {
      const has = task.assignees.some((a) => a.id === assignee.id);
      if (remove) return { assignees: task.assignees.filter((a) => a.id !== assignee.id) };
      return has ? null : { assignees: [...task.assignees, assignee] };
    },
  };
}

// 期限を揃える。null は期限を消す(期限の無いタスクは送らない)
export function dueDateAction(dueDate: string | null): BulkAction {
  return {
    kind: "update",
    patchFor: (task) => ((task.dueDate ?? null) === dueDate ? null : { dueDate }),
  };
}

// 選んだ中の親子を、子から順の段に分ける(段の中は並列に消してよい)。
// 段は「選んだ子孫の中で一番深いものまでの段数」で決まり、選んでいない親は無視する
export function deletionWaves(tasks: Task[]): Task[][] {
  const selected = new Set(tasks.map((t) => t.id));
  const childrenOf = new Map<string, Task[]>();
  for (const t of tasks) {
    if (t.parentId !== undefined && selected.has(t.parentId)) {
      childrenOf.set(t.parentId, [...(childrenOf.get(t.parentId) ?? []), t]);
    }
  }
  const heights = new Map<string, number>();
  const heightOf = (t: Task): number => {
    const cached = heights.get(t.id);
    if (cached !== undefined) return cached;
    const h = Math.max(-1, ...(childrenOf.get(t.id) ?? []).map(heightOf)) + 1;
    heights.set(t.id, h);
    return h;
  };
  const waves: Task[][] = [];
  for (const t of tasks) {
    const h = heightOf(t);
    (waves[h] ??= []).push(t);
  }
  return waves;
}

/** 同時に走らせる数を limit までに抑えて、全件に fn を適用する。fn は throw しない前提。 */
export async function runLimited<T>(items: T[], limit: number, fn: (item: T) => Promise<void>): Promise<void> {
  let next = 0;
  const worker = async () => {
    while (next < items.length) {
      const item = items[next++] as T;
      await fn(item);
    }
  };
  await Promise.all(Array.from({ length: Math.min(limit, items.length) }, worker));
}

export async function runBulk(
  api: Api,
  workspaceId: string,
  tasks: Task[],
  action: BulkAction,
): Promise<BulkResult> {
  const failed: BulkResult["failed"] = [];
  const attempt = async (task: Task, call: () => Promise<unknown>) => {
    try {
      await call();
    } catch (error) {
      failed.push({ task, error });
    }
  };
  const params = (task: Task) => ({ params: { path: { workspaceId, taskId: task.id } } });

  if (action.kind === "update") {
    await runLimited(tasks, CONCURRENCY, async (task) => {
      const patch = action.patchFor(task);
      if (patch === null) return;
      await attempt(task, () =>
        api.PATCH("/api/workspaces/{workspaceId}/tasks/{taskId}", { ...params(task), body: patch }),
      );
    });
  } else {
    // 子のあるタスクは消せない(409)ので、子の段から順に消す
    for (const wave of deletionWaves(tasks)) {
      await runLimited(wave, CONCURRENCY, (task) =>
        attempt(task, () => api.DELETE("/api/workspaces/{workspaceId}/tasks/{taskId}", params(task))),
      );
    }
  }
  return { total: tasks.length, failed };
}

export function bulkFailedMessage(action: BulkAction, result: BulkResult): string | null {
  const n = result.failed.length;
  if (n === 0) return null;
  const head = `${result.total} 件中 ${n} 件を`;
  if (action.kind === "update") return `${head}変えられませんでした`;
  const hasChildren = result.failed.some((f) => f.error instanceof ApiError && f.error.status === 409);
  return `${head}削除できませんでした${hasChildren ? "(子タスクのあるタスクは削除できません)" : ""}`;
}
