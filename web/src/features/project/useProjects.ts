import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";

export type Project = components["schemas"]["Project"];

/** 自分が見られるプロジェクトの一覧(見られるかはサーバが決める)。project.changed で取り直す。 */
export function useProjects(workspaceId: string): UseQueryResult<Project[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["projects", workspaceId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/projects", {
        params: { path: { workspaceId } },
      });
      if (data === undefined) {
        throw new Error("empty projects response");
      }
      return data;
    },
  });
}
