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

function approveFailedMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 403) return "この提案を承認する権限がありません";
  if (error instanceof ApiError && error.status === 409)
    return "この提案は承認できませんでした。返信で提案が作り直されたか、タスクやエージェントの状態が変わっています";
  if (error instanceof ApiError && error.status === 404) return "この提案は見られなくなりました";
  return "提案を承認できませんでした。時間をおいてもう一度試してください";
}

/** 子タスクへの分割の提案を承認する。成功したら、終わった run・できた子タスク・終わりのコメントを取り直す。 */
export function useApproveProposal(workspaceId: string, taskId: string) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  const invalidate = (...keys: string[][]) =>
    Promise.all(keys.map((queryKey) => queryClient.invalidateQueries({ queryKey })));
  const runs = ["agentRuns", workspaceId, taskId];
  const comments = ["comments", workspaceId, taskId];
  return useMutation({
    mutationFn: async (input: { runId: string; commentId: string }) => {
      await api.POST("/api/workspaces/{workspaceId}/agent-runs/{runId}/approve-proposal", {
        params: { path: { workspaceId, runId: input.runId } },
        body: { commentId: input.commentId },
      });
    },
    onSuccess: () => invalidate(runs, comments, ["tasks", workspaceId], ["relations", workspaceId]),
    onError: async (error) => {
      showNotice(approveFailedMessage(error));
      // 手元の提案が古い。取り直しが済むまで待ち、その間は呼び出し側の onError(ボタンを戻す)を呼ばせない
      if (error instanceof ApiError && error.status === 409) await invalidate(runs, comments);
    },
  });
}
