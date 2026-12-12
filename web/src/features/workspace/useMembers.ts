import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";
import { useSession } from "../session/useSession";

export type Member = components["schemas"]["Member"];
export type WorkspaceRole = components["schemas"]["WorkspaceRole"];

/** ワークスペースのメンバー(人とエージェント)。設定の変更にイベントは無いので、開いたときと自分の更新の後に取り直す。 */
export function useMembers(workspaceId: string): UseQueryResult<Member[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["members", workspaceId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/members", {
        params: { path: { workspaceId } },
      });
      if (data === undefined) {
        throw new Error("empty members response");
      }
      return data;
    },
  });
}

/** ログイン中の利用者のワークスペースでのロール。メンバーを読み込むまでは undefined(操作は出さない)。 */
export function useMyRole(workspaceId: string): WorkspaceRole | undefined {
  const me = useSession().data;
  const members = useMembers(workspaceId).data;
  return members?.find((m) => m.principal.kind === "user" && m.principal.id === me?.id)?.role;
}
