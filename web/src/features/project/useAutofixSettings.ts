import { useMutation, useQuery, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { ApiError } from "../../api/client";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";

export type AutofixSettings = components["schemas"]["AutofixSettings"];
export type AutofixSettingsUpdate = components["schemas"]["AutofixSettingsUpdate"];
export type AutofixWarning = components["schemas"]["AutofixWarning"];

/** プロジェクトの「Renovate の CI 失敗を自動で直す」設定(キー `["autofix-settings", ws, projectId]`)。 */
export function useAutofixSettings(workspaceId: string, projectId: string): UseQueryResult<AutofixSettings> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["autofix-settings", workspaceId, projectId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/projects/{projectId}/autofix-settings", {
        params: { path: { workspaceId, projectId } },
      });
      if (data === undefined) {
        throw new Error("empty autofix settings response");
      }
      return data;
    },
  });
}

function failedMessage(error: unknown): string {
  const failed = "自動修正の設定を保存できませんでした";
  if (error instanceof ApiError && error.status === 400) {
    return `${failed}。選んだ値を確かめてください(${error.message})`;
  }
  if (error instanceof ApiError && error.status === 403) {
    return `${failed}。この操作をする権限がありません`;
  }
  if (error instanceof ApiError && error.status === 404) {
    return `${failed}。プロジェクトが見つかりません`;
  }
  if (error instanceof ApiError && error.status === 409) {
    return `${failed}。同じリポジトリを、ほかのプロジェクトが自動で直しています`;
  }
  return `${failed}。時間をおいてもう一度試してください`;
}

/**
 * 設定を変える。オン・オフでサービスアカウントがプロジェクトの参加者に入る・外れ、最初のオンではワークスペースの
 * メンバーにもなるので、設定のほかにプロジェクトとメンバーも取り直す。
 */
export function useUpdateAutofixSettings(workspaceId: string, projectId: string) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: AutofixSettingsUpdate) => {
      const { data } = await api.PUT("/api/workspaces/{workspaceId}/projects/{projectId}/autofix-settings", {
        params: { path: { workspaceId, projectId } },
        body,
      });
      return data;
    },
    onSuccess: async (settings) => {
      if (settings !== undefined) {
        queryClient.setQueryData(["autofix-settings", workspaceId, projectId], settings);
      }
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ["autofix-settings", workspaceId, projectId] }),
        queryClient.invalidateQueries({ queryKey: ["project", workspaceId, projectId] }),
        queryClient.invalidateQueries({ queryKey: ["projects", workspaceId] }),
        queryClient.invalidateQueries({ queryKey: ["members", workspaceId] }),
      ]);
    },
    onError: (error) => showNotice(failedMessage(error)),
  });
}
