import { useMutation, useQuery, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { ApiError } from "../../api/client";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";

export type WorkRepository = components["schemas"]["WorkRepository"];
export type WorkRepositoryCreate = components["schemas"]["WorkRepositoryCreate"];
export type WorkRepositoryUpdate = components["schemas"]["WorkRepositoryUpdate"];
export type GithubRepository = components["schemas"]["GithubRepository"];

/** プロジェクトの作業するリポジトリ(キー `["work-repositories", ws, projectId]`)。 */
export function useWorkRepositories(workspaceId: string, projectId: string): UseQueryResult<WorkRepository[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["work-repositories", workspaceId, projectId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/projects/{projectId}/work-repositories", {
        params: { path: { workspaceId, projectId } },
      });
      if (data === undefined) {
        throw new Error("empty work repositories response");
      }
      return data;
    },
  });
}

/**
 * 登録の候補(GitHub App が入っているリポジトリ。キー `["github-repositories", ws]`)。
 * サーバが GitHub を呼ぶので、候補を開いたとき(enabled)だけ取る。
 */
export function useGithubRepositories(workspaceId: string, enabled: boolean): UseQueryResult<GithubRepository[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["github-repositories", workspaceId],
    enabled,
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/github/repositories", {
        params: { path: { workspaceId } },
      });
      if (data === undefined) {
        throw new Error("empty github repositories response");
      }
      return data;
    },
  });
}

// failed は「〜できませんでした」の文
function failedMessage(error: unknown, failed: string): string {
  if (error instanceof ApiError && error.status === 400) {
    return `${failed}。入力を確かめてください(${error.message})`;
  }
  if (error instanceof ApiError && error.status === 403) {
    return `${failed}。この操作をする権限がありません`;
  }
  if (error instanceof ApiError && error.status === 404) {
    return `${failed}。プロジェクトかリポジトリが見つかりません`;
  }
  if (error instanceof ApiError && error.status === 409) {
    return `${failed}。すでに登録されていないか確かめてください`;
  }
  return `${failed}。時間をおいてもう一度試してください`;
}

// also: 成功時に、一覧のほかに取り直すクエリのキー
function useWorkRepositoryWrite<V>(
  workspaceId: string,
  projectId: string,
  failed: string,
  run: (vars: V) => Promise<unknown>,
  also: readonly (readonly unknown[])[] = [],
) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: run,
    onSuccess: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: ["work-repositories", workspaceId, projectId] }),
        ...also.map((queryKey) => queryClient.invalidateQueries({ queryKey })),
      ]),
    onError: (error) => showNotice(failedMessage(error, failed)),
  });
}

export function useCreateWorkRepository(workspaceId: string, projectId: string) {
  const { api } = useApp();
  return useWorkRepositoryWrite(workspaceId, projectId, "リポジトリを登録できませんでした", (body: WorkRepositoryCreate) =>
    api.POST("/api/workspaces/{workspaceId}/projects/{projectId}/work-repositories", {
      params: { path: { workspaceId, projectId } },
      body,
    }),
  );
}

export function useUpdateWorkRepository(workspaceId: string, projectId: string) {
  const { api } = useApp();
  return useWorkRepositoryWrite(
    workspaceId,
    projectId,
    "リポジトリを変更できませんでした",
    ({ id, body }: { id: string; body: WorkRepositoryUpdate }) =>
      api.PATCH("/api/workspaces/{workspaceId}/projects/{projectId}/work-repositories/{repositoryId}", {
        params: { path: { workspaceId, projectId, repositoryId: id } },
        body,
      }),
  );
}

// 自動修正に選んだリポジトリを外すと設定がオフになり、サービスアカウントが参加者から外れるので、設定とプロジェクトも取り直す
export function useDeleteWorkRepository(workspaceId: string, projectId: string) {
  const { api } = useApp();
  return useWorkRepositoryWrite(
    workspaceId,
    projectId,
    "リポジトリを外せませんでした",
    (id: string) =>
      api.DELETE("/api/workspaces/{workspaceId}/projects/{projectId}/work-repositories/{repositoryId}", {
        params: { path: { workspaceId, projectId, repositoryId: id } },
      }),
    [
      ["autofix-settings", workspaceId, projectId],
      ["project", workspaceId, projectId],
    ],
  );
}
