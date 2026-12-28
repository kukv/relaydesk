import { keepPreviousData, useMutation, useQuery, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { ApiError } from "../../api/client";
import type { components } from "../../api/schema.gen";
import { readAllPages } from "../../api/allPages";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";
import type { Label, Milestone, ProjectProperty, Status, Task, Team } from "./view";

export type TaskUpdateInput = components["schemas"]["TaskUpdateInput"];

// プロジェクトのタスクの表示が使うデータ。
// tasks・milestones・project-properties は SSE(task.changed / project.changed)で取り直す。
// statuses・labels・teams はワークスペースの設定でイベントが無いので、開いたときと自分の更新の後に取り直す。

// プロジェクトごとのクエリの任意の指定。keepPrevious はプロジェクトが変わって取り直す間も前のプロジェクトの値を返す
// (詳細を開いたままタスクが別のプロジェクトへ移ったとき、読み込み中に戻して入力中の値を捨てないため)
type ProjectQueryOptions = { keepPrevious?: boolean };

function required<T>(data: T | undefined, what: string): T {
  if (data === undefined) {
    throw new Error(`empty ${what} response`);
  }
  return data;
}

/** プロジェクトのタスクの全件(子タスクも平らに入る)。 */
export function useTasks(
  workspaceId: string,
  projectId: string,
  opts: ProjectQueryOptions = {},
): UseQueryResult<Task[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["tasks", workspaceId, projectId],
    placeholderData: opts.keepPrevious ? keepPreviousData : undefined,
    queryFn: ({ signal }) =>
      readAllPages("tasks", signal, (cursor) =>
        api.GET("/api/workspaces/{workspaceId}/projects/{projectId}/tasks", {
          params: { path: { workspaceId, projectId }, query: { cursor } },
          signal,
        }),
      ),
  });
}

/** ワークスペースのステータス(並び順)。 */
export function useStatuses(workspaceId: string): UseQueryResult<Status[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["statuses", workspaceId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/statuses", {
        params: { path: { workspaceId } },
      });
      return required(data, "statuses");
    },
  });
}

export function useLabels(workspaceId: string): UseQueryResult<Label[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["labels", workspaceId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/labels", {
        params: { path: { workspaceId } },
      });
      return required(data, "labels");
    },
  });
}

export function useTeams(workspaceId: string): UseQueryResult<Team[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["teams", workspaceId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/teams", {
        params: { path: { workspaceId } },
      });
      return required(data, "teams");
    },
  });
}

export function useMilestones(
  workspaceId: string,
  projectId: string,
  opts: ProjectQueryOptions = {},
): UseQueryResult<Milestone[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["milestones", workspaceId, projectId],
    placeholderData: opts.keepPrevious ? keepPreviousData : undefined,
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/projects/{projectId}/milestones", {
        params: { path: { workspaceId, projectId } },
      });
      return required(data, "milestones");
    },
  });
}

/** プロジェクトから見たプロパティの定義(選択の有無つき)。表示に使うものは visibleProperties で絞る。 */
export function useProjectProperties(
  workspaceId: string,
  projectId: string,
  opts: ProjectQueryOptions = {},
): UseQueryResult<ProjectProperty[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["project-properties", workspaceId, projectId],
    placeholderData: opts.keepPrevious ? keepPreviousData : undefined,
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/projects/{projectId}/properties", {
        params: { path: { workspaceId, projectId } },
      });
      return required(data, "project properties");
    },
  });
}

/**
 * ステータスを変える PATCH の中身。重複扱いのステータスには重複元(duplicateOf)を付ける(サーバが必須にしている)。
 * 重複扱いなのに重複元が無いときは投げる(呼ぶ側が DuplicateOfDialog を通し忘れたことに気づけるように)。
 */
export function statusChangePatch(status: Status, duplicateOf?: string): TaskUpdateInput {
  if (!status.duplicate) {
    return { statusId: status.id };
  }
  if (duplicateOf === undefined) {
    throw new Error(`statusChangePatch: duplicateOf is required for status ${status.id}`);
  }
  return { statusId: status.id, duplicateOf };
}

export function updateFailedMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 400) {
    return "この変更はできません。選んだ値(重複元のタスクなど)を確かめてください";
  }
  if (error instanceof ApiError && error.status === 403) {
    return "このタスクを変える権限がありません";
  }
  if (error instanceof ApiError && error.status === 404) {
    return "このタスクは見られなくなりました";
  }
  if (error instanceof ApiError && error.status === 409) {
    return "その重複元との関連はすでにあります";
  }
  return "タスクを更新できませんでした。時間をおいてもう一度試してください";
}

/**
 * タスクの部分更新(PATCH /tasks/{id})。成功したら一覧・詳細・マイタスク・詳細の履歴と関連を取り直す。
 * 失敗はここで通知する(呼ぶ側は mutate の onError で表示を戻すなどだけをする)。
 */
export function useUpdateTask(workspaceId: string) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async ({ task, patch }: { task: Task; patch: TaskUpdateInput }) => {
      const { data } = await api.PATCH("/api/workspaces/{workspaceId}/tasks/{taskId}", {
        params: { path: { workspaceId, taskId: task.id } },
        body: patch,
      });
      return required(data, "task");
    },
    onSuccess: (_data, { task }) =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: ["tasks", workspaceId, task.projectId] }),
        queryClient.invalidateQueries({ queryKey: ["task", workspaceId, task.id] }),
        queryClient.invalidateQueries({ queryKey: ["my-tasks", workspaceId] }),
        // 詳細の最終更新者(アクティビティ)と、重複扱いで作られた関連
        queryClient.invalidateQueries({ queryKey: ["activities", workspaceId, task.id] }),
        queryClient.invalidateQueries({ queryKey: ["relations", workspaceId, task.id] }),
      ]),
    onError: (error) => showNotice(updateFailedMessage(error)),
  });
}
