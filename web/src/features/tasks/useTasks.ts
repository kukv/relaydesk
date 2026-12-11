import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import { useApp } from "../../app/AppProviders";
import type { Label, Milestone, ProjectProperty, Status, Task, Team } from "./view";

// プロジェクトのタスクの表示が使うデータ。
// tasks・milestones・project-properties は SSE(task.changed / project.changed)で取り直す。
// statuses・labels・teams はワークスペースの設定でイベントが無いので、開いたときと自分の更新の後に取り直す。

function required<T>(data: T | undefined, what: string): T {
  if (data === undefined) {
    throw new Error(`empty ${what} response`);
  }
  return data;
}

/** プロジェクトのタスクの全件(子タスクも平らに入る)。 */
export function useTasks(workspaceId: string, projectId: string): UseQueryResult<Task[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["tasks", workspaceId, projectId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/projects/{projectId}/tasks", {
        params: { path: { workspaceId, projectId } },
      });
      return required(data, "tasks");
    },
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

export function useMilestones(workspaceId: string, projectId: string): UseQueryResult<Milestone[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["milestones", workspaceId, projectId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/projects/{projectId}/milestones", {
        params: { path: { workspaceId, projectId } },
      });
      return required(data, "milestones");
    },
  });
}

/** プロジェクトから見たプロパティの定義(選択の有無つき)。表示に使うものは visibleProperties で絞る。 */
export function useProjectProperties(workspaceId: string, projectId: string): UseQueryResult<ProjectProperty[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["project-properties", workspaceId, projectId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/projects/{projectId}/properties", {
        params: { path: { workspaceId, projectId } },
      });
      return required(data, "project properties");
    },
  });
}
