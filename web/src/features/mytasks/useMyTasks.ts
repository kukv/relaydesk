import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import { readAllPages } from "../../api/allPages";
import { useApp } from "../../app/AppProviders";
import type { Task } from "../tasks/view";

/**
 * 自分か、自分が入っているチームが担当のタスク(見られるプロジェクトのものだけ。どれを返すかはサーバが決める)。
 * task.changed・task.removed・project.changed で取り直す(useWorkspaceEvents の keysFor)。
 */
export function useMyTasks(workspaceId: string): UseQueryResult<Task[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["my-tasks", workspaceId],
    queryFn: ({ signal }) =>
      readAllPages("my-tasks", signal, (cursor) =>
        api.GET("/api/workspaces/{workspaceId}/my-tasks", {
          params: { path: { workspaceId }, query: { cursor } },
          signal,
        }),
      ),
  });
}
