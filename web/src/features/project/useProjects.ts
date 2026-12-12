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

/**
 * アーカイブしていないプロジェクトだけを、順序を保って返す。サイドメニューや移動先のような「選ぶ・たどる」所で使う。
 * タスクのキーや名前を id から引く辞書の用途には使わない(アーカイブ済みのプロジェクトのタスクも引けなければならない)。
 */
export function activeProjects(projects: Project[]): Project[] {
  return projects.filter((p) => !p.archived);
}
