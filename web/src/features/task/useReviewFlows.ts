import { useMutation, useQuery, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { ApiError } from "../../api/client";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";

export type ReviewFlow = components["schemas"]["AgentReviewFlow"];

/** タスクの自動レビューの流れ(新しい順)。キー `["agentReviewFlows", ws, taskId]`。SSE の agent_run.changed が run と一緒に無効化する。 */
export function useReviewFlows(workspaceId: string, taskId: string, enabled = true): UseQueryResult<ReviewFlow[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["agentReviewFlows", workspaceId, taskId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/tasks/{taskId}/agent-review-flows", {
        params: { path: { workspaceId, taskId } },
      });
      if (data === undefined) throw new Error("empty review flows response");
      return data;
    },
    enabled,
  });
}

function cancelFailedMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 403) return "この流れをやめる権限がありません";
  if (error instanceof ApiError && error.status === 409) return "この流れはすでに進んでいます";
  if (error instanceof ApiError && error.status === 404) return "この流れは見られなくなりました";
  return "流れをやめられませんでした。時間をおいてもう一度試してください";
}

/** 待っている流れをやめる。成功も 409(すでに進んだ)も、流れと run を取り直す。失敗は通知で知らせる。 */
export function useCancelReviewFlow(workspaceId: string, taskId: string) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  const refresh = () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: ["agentReviewFlows", workspaceId, taskId] }),
      queryClient.invalidateQueries({ queryKey: ["agentRuns", workspaceId, taskId] }),
    ]);
  return useMutation({
    mutationFn: async (flowId: string) => {
      await api.POST("/api/workspaces/{workspaceId}/agent-review-flows/{flowId}/cancel", {
        params: { path: { workspaceId, flowId } },
      });
    },
    onSuccess: refresh,
    onError: async (error) => {
      showNotice(cancelFailedMessage(error));
      if (error instanceof ApiError && error.status === 409) await refresh();
    },
  });
}
