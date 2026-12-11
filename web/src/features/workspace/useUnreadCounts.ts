import { useQueries, useQuery, type UseQueryResult } from "@tanstack/react-query";
import type { Api } from "../../api/client";
import { useApp } from "../../app/AppProviders";
import { useWorkspaces } from "./useWorkspaces";

async function fetchUnreadCount(api: Api, workspaceId: string): Promise<number> {
  const { data } = await api.GET("/api/workspaces/{workspaceId}/notifications/unread-count", {
    params: { path: { workspaceId } },
  });
  if (data === undefined) {
    throw new Error("empty unread-count response");
  }
  return data.count;
}

/** 表示中のワークスペースの未読数。SSE のイベントで取り直す(useWorkspaceEvents)。 */
export function useUnreadCount(workspaceId: string): UseQueryResult<number> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["unread-count", workspaceId],
    queryFn: () => fetchUnreadCount(api, workspaceId),
  });
}

// 表示中でないワークスペースには SSE を張らないので、一定の間隔で取り直す
const OTHER_REFETCH_MS = 60_000;

/** 表示中でない所属ワークスペースの未読数の合計。取れなかったワークスペースは 0 と数える。 */
export function useOtherUnreadCounts(currentWorkspaceId: string): number {
  const { api } = useApp();
  const others = (useWorkspaces().data ?? []).filter((w) => w.id !== currentWorkspaceId);
  return useQueries({
    queries: others.map((w) => ({
      queryKey: ["unread-count", w.id],
      queryFn: () => fetchUnreadCount(api, w.id),
      refetchInterval: OTHER_REFETCH_MS,
    })),
    combine: (results) => results.reduce((sum, r) => sum + (r.data ?? 0), 0),
  });
}
