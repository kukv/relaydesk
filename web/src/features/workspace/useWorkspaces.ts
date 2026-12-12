import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";

export type Workspace = components["schemas"]["Workspace"];

/** ログイン中の利用者が所属するワークスペースの一覧。 */
export function useWorkspaces(): UseQueryResult<Workspace[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["workspaces"],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces");
      if (data === undefined) {
        throw new Error("empty workspaces response");
      }
      return data;
    },
  });
}

/** ワークスペース 1 つ(キー `["workspace", ws]`。メンバーでなければ 404)。名前と説明は設定の「一般」で変える。 */
export function useWorkspace(workspaceId: string): UseQueryResult<Workspace> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["workspace", workspaceId],
    retry: false,
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}", {
        params: { path: { workspaceId } },
      });
      if (data === undefined) {
        throw new Error("empty workspace response");
      }
      return data;
    },
  });
}

const LAST_WORKSPACE_KEY = "relaydesk.lastWorkspaceId";

/** 最後に開いたワークスペースを覚える(/ の行き先に使う)。 */
export function rememberWorkspace(id: string): void {
  localStorage.setItem(LAST_WORKSPACE_KEY, id);
}

export function lastWorkspaceId(): string | null {
  return localStorage.getItem(LAST_WORKSPACE_KEY);
}
