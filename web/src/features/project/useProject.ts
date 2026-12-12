import { useMutation, useQuery, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { ApiError } from "../../api/client";
import type { components, operations } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";
import type { Milestone, Property, ProjectProperty } from "../tasks/view";
import type { Project } from "./useProjects";

/** プロジェクトの PATCH の本文(全置換。省いた項目は消える)。 */
export type ProjectPatchBody = operations["updateProject"]["requestBody"]["content"]["application/json"];
/** マイルストーンの PATCH の本文(全置換。省いた項目は消える)。 */
export type MilestonePatchBody = operations["updateMilestone"]["requestBody"]["content"]["application/json"];
export type MilestoneCreateBody = operations["createMilestone"]["requestBody"]["content"]["application/json"];
export type PropertyCreateInput = components["schemas"]["PropertyCreateInput"];
export type ParticipantKind = components["schemas"]["ParticipantKind"];

// 値が undefined の項目は本文から落とす(期間は省くと「無し」になる)
function defined<T extends object>(o: T): T {
  return Object.fromEntries(Object.entries(o).filter(([, v]) => v !== undefined)) as T;
}

/**
 * プロジェクトの PATCH の本文を、今の値に change を重ねて作る。PATCH は全置換なので、変えない項目も今の値を載せる。
 * 期間を消すときは change に `startDate: undefined` のように渡す。
 */
export function projectPatch(project: Project, change: Partial<ProjectPatchBody>): ProjectPatchBody {
  const { name, description, startDate, endDate, status, visibility } = project;
  return defined({ name, description, startDate, endDate, status, visibility, ...change });
}

/** マイルストーンの PATCH の本文(projectPatch と同じく全置換)。 */
export function milestonePatch(m: Milestone, change: Partial<MilestonePatchBody>): MilestonePatchBody {
  const { name, description, startDate, dueDate, status } = m;
  return defined({ name, description, startDate, dueDate, status, ...change });
}

export function isProjectGone(error: unknown): boolean {
  return error instanceof ApiError && error.status === 404;
}

/** プロジェクト 1 つ(キー `["project", ws, id]`。project.changed で取り直す。見られなければ 404)。 */
export function useProject(workspaceId: string, projectId: string): UseQueryResult<Project> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["project", workspaceId, projectId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/projects/{projectId}", {
        params: { path: { workspaceId, projectId } },
      });
      if (data === undefined) {
        throw new Error("empty project response");
      }
      return data;
    },
    retry: false,
  });
}

/** AI 用のプロジェクトコンテキスト(Markdown)。キー `["project-context", ws, id]`。 */
export function useProjectContext(workspaceId: string, projectId: string): UseQueryResult<string> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["project-context", workspaceId, projectId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/projects/{projectId}/context", {
        params: { path: { workspaceId, projectId } },
      });
      if (data === undefined) {
        throw new Error("empty context response");
      }
      return data.context;
    },
  });
}

// failed は「〜できませんでした」の文。英語のサーバの文言には、利用者がすることの分かる日本語を添える
function failedMessage(error: unknown, failed: string): string {
  if (error instanceof ApiError && error.status === 400) {
    return `${failed}。入力を確かめてください(${error.message})`;
  }
  if (error instanceof ApiError && error.status === 403) {
    return `${failed}。この操作をする権限がありません`;
  }
  if (error instanceof ApiError && error.status === 404) {
    return "このプロジェクトは見られなくなりました";
  }
  if (error instanceof ApiError && error.status === 409) {
    return `${failed}。同じ名前が無いか、今の状態を確かめてください(${error.message})`;
  }
  return `${failed}。時間をおいてもう一度試してください`;
}

// プロジェクトの書き込みの共通の後始末: 返ったプロジェクトを入れ、一覧(サイドメニュー)を取り直す
function useProjectWrite<V>(
  workspaceId: string,
  projectId: string,
  failed: string,
  run: (vars: V) => Promise<Project | undefined>,
  // 成功時に、一覧のほかに取り直すクエリのキー
  also: readonly (readonly unknown[])[] = [],
) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: run,
    onSuccess: async (project) => {
      if (project !== undefined) {
        queryClient.setQueryData(["project", workspaceId, projectId], project);
      }
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ["project", workspaceId, projectId] }),
        queryClient.invalidateQueries({ queryKey: ["projects", workspaceId] }),
        ...also.map((queryKey) => queryClient.invalidateQueries({ queryKey })),
      ]);
    },
    onError: (error) => showNotice(failedMessage(error, failed)),
  });
}

/** 名前・説明・期間・ステータス・公開範囲の変更(全置換の本文は projectPatch で作る)。 */
export function useUpdateProject(workspaceId: string, projectId: string) {
  const { api } = useApp();
  return useProjectWrite(workspaceId, projectId, "プロジェクトを変更できませんでした", async (body: ProjectPatchBody) => {
    const { data } = await api.PATCH("/api/workspaces/{workspaceId}/projects/{projectId}", {
      params: { path: { workspaceId, projectId } },
      body,
    });
    return data;
  });
}

export function useAddParticipant(workspaceId: string, projectId: string) {
  const { api } = useApp();
  return useProjectWrite(
    workspaceId,
    projectId,
    "参加者を追加できませんでした",
    async ({ kind, id }: { kind: ParticipantKind; id: string }) => {
      const { data } = await api.PUT(
        "/api/workspaces/{workspaceId}/projects/{projectId}/participants/{kind}/{participantId}",
        { params: { path: { workspaceId, projectId, kind, participantId: id } } },
      );
      return data;
    },
  );
}

// 204 を返すので、取り直しで反映する
export function useRemoveParticipant(workspaceId: string, projectId: string) {
  const { api } = useApp();
  return useProjectWrite(
    workspaceId,
    projectId,
    "参加者を外せませんでした",
    async ({ kind, id }: { kind: ParticipantKind; id: string }) => {
      await api.DELETE("/api/workspaces/{workspaceId}/projects/{projectId}/participants/{kind}/{participantId}", {
        params: { path: { workspaceId, projectId, kind, participantId: id } },
      });
      return undefined;
    },
  );
}

export function useTransferOwner(workspaceId: string, projectId: string) {
  const { api } = useApp();
  return useProjectWrite(workspaceId, projectId, "オーナーを移せませんでした", async (userId: string) => {
    const { data } = await api.PUT("/api/workspaces/{workspaceId}/projects/{projectId}/owner", {
      params: { path: { workspaceId, projectId } },
      body: { userId },
    });
    return data;
  });
}

export function useArchiveProject(workspaceId: string, projectId: string) {
  const { api } = useApp();
  // マイタスクはアーカイブ済みのプロジェクトを除くので、一緒に取り直す
  return useProjectWrite(
    workspaceId,
    projectId,
    "アーカイブできませんでした",
    async () => {
      const { data } = await api.POST("/api/workspaces/{workspaceId}/projects/{projectId}/archive", {
        params: { path: { workspaceId, projectId } },
      });
      return data;
    },
    [["my-tasks", workspaceId]],
  );
}

export function useUnarchiveProject(workspaceId: string, projectId: string) {
  const { api } = useApp();
  // マイタスクはアーカイブ済みのプロジェクトを除くので、一緒に取り直す
  return useProjectWrite(
    workspaceId,
    projectId,
    "アーカイブを解除できませんでした",
    async () => {
      const { data } = await api.POST("/api/workspaces/{workspaceId}/projects/{projectId}/unarchive", {
        params: { path: { workspaceId, projectId } },
      });
      return data;
    },
    [["my-tasks", workspaceId]],
  );
}

export function usePutContext(workspaceId: string, projectId: string) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (context: string) => {
      const { data } = await api.PUT("/api/workspaces/{workspaceId}/projects/{projectId}/context", {
        params: { path: { workspaceId, projectId } },
        body: { context },
      });
      return data;
    },
    onSuccess: async (data) => {
      if (data !== undefined) {
        queryClient.setQueryData(["project-context", workspaceId, projectId], data.context);
      }
      await queryClient.invalidateQueries({ queryKey: ["project-context", workspaceId, projectId] });
    },
    onError: (error) => showNotice(failedMessage(error, "コンテキストを保存できませんでした")),
  });
}

// プロパティの書き込みの後は、プロジェクトから見た定義の一覧を取り直す(タスクの表示もこれを見る)
function usePropertyWrite<V>(workspaceId: string, projectId: string, failed: string, run: (vars: V) => Promise<unknown>) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: run,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["project-properties", workspaceId, projectId] }),
    onError: (error) => showNotice(failedMessage(error, failed)),
  });
}

/**
 * 使う共通のプロパティを ids にする(全体を送る)。ids は今の選択(アーカイブした定義を含む)から作る。
 */
export function usePutPropertySelection(workspaceId: string, projectId: string) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  return usePropertyWrite(workspaceId, projectId, "使うプロパティを変更できませんでした", async (ids: string[]) => {
    const { data } = await api.PUT("/api/workspaces/{workspaceId}/projects/{projectId}/properties/selection", {
      params: { path: { workspaceId, projectId } },
      body: { ids },
    });
    // 返るのは変えた後のプロジェクトから見た一覧(共通と専用の定義)
    if (data !== undefined) {
      queryClient.setQueryData<ProjectProperty[]>(["project-properties", workspaceId, projectId], data);
    }
  });
}

export function useCreateProjectProperty(workspaceId: string, projectId: string) {
  const { api } = useApp();
  return usePropertyWrite(
    workspaceId,
    projectId,
    "プロパティを追加できませんでした",
    async (body: PropertyCreateInput): Promise<Property | undefined> => {
      const { data } = await api.POST("/api/workspaces/{workspaceId}/projects/{projectId}/properties", {
        params: { path: { workspaceId, projectId } },
        body,
      });
      return data;
    },
  );
}

// マイルストーンの書き込みの後は、一覧と、マイルストーンを出すタスクの表示を取り直す
function useMilestoneWrite<V>(workspaceId: string, projectId: string, failed: string, run: (vars: V) => Promise<unknown>) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: run,
    onSuccess: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: ["milestones", workspaceId, projectId] }),
        queryClient.invalidateQueries({ queryKey: ["tasks", workspaceId, projectId] }),
      ]),
    onError: (error) => showNotice(failedMessage(error, failed)),
  });
}

export function useCreateMilestone(workspaceId: string, projectId: string) {
  const { api } = useApp();
  return useMilestoneWrite(workspaceId, projectId, "マイルストーンを追加できませんでした", async (body: MilestoneCreateBody) => {
    const { data } = await api.POST("/api/workspaces/{workspaceId}/projects/{projectId}/milestones", {
      params: { path: { workspaceId, projectId } },
      body,
    });
    return data;
  });
}

export function useUpdateMilestone(workspaceId: string, projectId: string) {
  const { api } = useApp();
  return useMilestoneWrite(
    workspaceId,
    projectId,
    "マイルストーンを変更できませんでした",
    async ({ milestoneId, body }: { milestoneId: string; body: MilestonePatchBody }) => {
      const { data } = await api.PATCH(
        "/api/workspaces/{workspaceId}/projects/{projectId}/milestones/{milestoneId}",
        { params: { path: { workspaceId, projectId, milestoneId } }, body },
      );
      return data;
    },
  );
}

export function useDeleteMilestone(workspaceId: string, projectId: string) {
  const { api } = useApp();
  return useMilestoneWrite(workspaceId, projectId, "マイルストーンを削除できませんでした", async (milestoneId: string) => {
    await api.DELETE("/api/workspaces/{workspaceId}/projects/{projectId}/milestones/{milestoneId}", {
      params: { path: { workspaceId, projectId, milestoneId } },
    });
  });
}
