import { useMutation, useQuery, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { ApiError } from "../../api/client";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";

export type AgentRun = components["schemas"]["AgentRun"];
export type AgentRunStep = components["schemas"]["AgentRunStep"];
export type AgentRunQuestion = components["schemas"]["AgentRunQuestion"];

/** タスクのエージェントの run(API は新しい順で返す。タイムラインでは作成の時刻で並べ直す)。キー `["agentRuns", ws, taskId]`。SSE の agent_run.changed が無効化する。 */
export function useAgentRuns(workspaceId: string, taskId: string, enabled = true): UseQueryResult<AgentRun[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["agentRuns", workspaceId, taskId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/tasks/{taskId}/agent-runs", {
        params: { path: { workspaceId, taskId } },
      });
      if (data === undefined) throw new Error("empty agent runs response");
      return data;
    },
    enabled,
  });
}

function cancelFailedMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 403) return "この run を中止する権限がありません";
  if (error instanceof ApiError && error.status === 409) return "この run はすでに終わっています。";
  if (error instanceof ApiError && error.status === 404) return "この run は見られなくなりました";
  return "run を中止できませんでした。時間をおいてもう一度試してください";
}

/** run を中止する。成功したら run の一覧を取り直し、失敗は通知で知らせる。 */
export function useCancelAgentRun(workspaceId: string, taskId: string) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (runId: string) => {
      await api.POST("/api/workspaces/{workspaceId}/agent-runs/{runId}/cancel", {
        params: { path: { workspaceId, runId } },
      });
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["agentRuns", workspaceId, taskId] }),
    onError: (error) => showNotice(cancelFailedMessage(error)),
  });
}
