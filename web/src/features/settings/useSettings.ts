import { useMutation, useQuery, useQueryClient, type QueryKey, type UseQueryResult } from "@tanstack/react-query";
import { ApiError } from "../../api/client";
import { limitMessage } from "../../app/limitMessage";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";
import type { PropertyCreateInput } from "../project/useProject";
import type { Label, ProjectProperty, Property, Status, StatusCategory, Team } from "../tasks/view";
import type { WorkspaceRole } from "../workspace/useMembers";
import type { Workspace } from "../workspace/useWorkspaces";

// ワークスペースの設定の取得と書き込み。設定の変更にはイベントが無いので、
// 書き込みの後に該当の一覧を取り直す(画面を開いたときは useQuery が取る)。

export type Invitation = components["schemas"]["Invitation"];
export type PropertyUpdateInput = components["schemas"]["PropertyUpdateInput"];
export type PropertyOptionInput = components["schemas"]["PropertyOptionInput"];
export type TeamRole = components["schemas"]["TeamRole"];

/** 並びの from 番目を to 番目へ動かした新しい配列(元は変えない)。 */
export function reorder<T>(items: T[], from: number, to: number): T[] {
  const next = [...items];
  const [moved] = next.splice(from, 1);
  next.splice(to, 0, moved);
  return next;
}

/**
 * ステータスのドロップを受ける: 同じ分類の中で active を over の位置へ動かした、全体の ID の並び。
 * 分類は変えられないので、別の分類の上に落とした・動いていないときは null(送らない)。
 */
export function statusDropOrder(statuses: Status[], activeId: string, overId: string): string[] | null {
  const ids = statuses.map((s) => s.id);
  const from = ids.indexOf(activeId);
  const to = ids.indexOf(overId);
  if (from < 0 || to < 0 || from === to || statuses[from].category !== statuses[to].category) {
    return null;
  }
  return reorder(ids, from, to);
}

/** 並びのドロップを受ける: active を over の位置へ動かした ID の並び。動いていなければ null。 */
export function dropOrder(ids: string[], activeId: string, overId: string): string[] | null {
  const from = ids.indexOf(activeId);
  const to = ids.indexOf(overId);
  if (from < 0 || to < 0 || from === to) {
    return null;
  }
  return reorder(ids, from, to);
}

const isSelect = (type: Property["type"]) => type === "single_select" || type === "multi_select";

/**
 * プロパティの PATCH の本文。選択肢は消せないので、選択型では既存の選択肢をすべて(ID つきで)載せる。
 * change.options を渡すとそれを全体として使う(既存の ID を含めるのは呼ぶ側)。
 */
export function propertyPatch(
  property: Property,
  change: { name?: string; archived?: boolean; options?: PropertyOptionInput[] },
): PropertyUpdateInput {
  const body: PropertyUpdateInput = {
    name: change.name ?? property.name,
    archived: change.archived ?? property.archived,
  };
  if (isSelect(property.type)) {
    body.options =
      change.options ??
      property.options.map(({ id, name, color, archived }) => ({ id, name, color, archived }));
  }
  return body;
}

/** 招待を出し分ける: 未処理と期限切れ(承認・辞退・取り消し済みは出さない)。並びはサーバの作成順のまま。 */
export function splitInvitations(invitations: Invitation[]): { pending: Invitation[]; expired: Invitation[] } {
  return {
    pending: invitations.filter((i) => i.status === "pending"),
    expired: invitations.filter((i) => i.status === "expired"),
  };
}

// failed は「〜できませんでした」の文。サーバの文言(英語)には、利用者がすることの分かる日本語を添える
export function failedMessage(error: unknown, failed: string, conflict: string): string {
  const limit = limitMessage(error);
  if (limit !== undefined) {
    return `${failed}。${limit}`;
  }
  if (error instanceof ApiError && error.status === 400) {
    return `${failed}。入力を確かめてください(${error.message})`;
  }
  if (error instanceof ApiError && error.status === 403) {
    return `${failed}。この操作をする権限がありません`;
  }
  if (error instanceof ApiError && error.status === 404) {
    return `${failed}。すでに削除されたか、見られなくなりました。画面を開き直してください`;
  }
  if (error instanceof ApiError && error.status === 409) {
    return `${failed}。${conflict}(${error.message})`;
  }
  return `${failed}。時間をおいてもう一度試してください`;
}

const sameName = "同じ名前が無いか確かめてください";

// 設定の書き込みの共通の後始末: 成功で keys を取り直し、失敗は通知する。message を渡すと、通知の文をそれで決める(undefined なら通知しない)。
function useSettingsWrite<V, R>(
  keys: QueryKey[],
  failed: string,
  conflict: string,
  run: (vars: V) => Promise<R>,
  message: (error: unknown) => string | undefined = (error) => failedMessage(error, failed, conflict),
) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: run,
    onSuccess: () => Promise.all(keys.map((queryKey) => queryClient.invalidateQueries({ queryKey }))),
    onError: (error) => {
      const text = message(error);
      if (text !== undefined) showNotice(text);
    },
  });
}

// --- 一般 ---

/** 名前と説明の変更。PATCH は全置換なので、変えない方も今の値を載せる。 */
export function useUpdateWorkspace(workspaceId: string) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  return useSettingsWrite(
    [["workspace", workspaceId], ["workspaces"]],
    "ワークスペースを変更できませんでした",
    sameName,
    async (body: { name: string; description: string }): Promise<Workspace | undefined> => {
      const { data } = await api.PATCH("/api/workspaces/{workspaceId}", {
        params: { path: { workspaceId } },
        body,
      });
      if (data !== undefined) {
        queryClient.setQueryData(["workspace", workspaceId], data);
      }
      return data;
    },
  );
}

// --- メンバーと招待 ---

export function useUpdateMemberRole(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    [["members", workspaceId]],
    "ロールを変更できませんでした",
    "最後の管理者は降格できません",
    async ({ principalId, role }: { principalId: string; role: WorkspaceRole }) => {
      await api.PATCH("/api/workspaces/{workspaceId}/members/{principalId}", {
        params: { path: { workspaceId, principalId } },
        body: { role },
      });
    },
  );
}

// 外した人はチームからも外れるので、チームも取り直す
export function useRemoveMember(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    [["members", workspaceId], ["teams", workspaceId]],
    "メンバーを外せませんでした",
    "最後の管理者は外せません",
    async (principalId: string) => {
      await api.DELETE("/api/workspaces/{workspaceId}/members/{principalId}", {
        params: { path: { workspaceId, principalId } },
      });
    },
  );
}

/** ワークスペースの招待(全状態を作成順)。admin だけが取れるので、enabled で admin に限る。 */
export function useInvitations(workspaceId: string, enabled: boolean): UseQueryResult<Invitation[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["invitations", workspaceId],
    enabled,
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/invitations", {
        params: { path: { workspaceId } },
      });
      if (data === undefined) {
        throw new Error("empty invitations response");
      }
      return data;
    },
  });
}

export function useInvite(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    [["invitations", workspaceId]],
    "招待できませんでした",
    "すでにメンバーか、未処理の招待があります",
    async (email: string) => {
      await api.POST("/api/workspaces/{workspaceId}/invitations", {
        params: { path: { workspaceId } },
        body: { email },
      });
    },
  );
}

export function useResendInvitation(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    [["invitations", workspaceId]],
    "招待を再送できませんでした",
    "招待の状態を確かめてください",
    async (invitationId: string) => {
      await api.POST("/api/workspaces/{workspaceId}/invitations/{invitationId}/resend", {
        params: { path: { workspaceId, invitationId } },
      });
    },
  );
}

export function useRevokeInvitation(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    [["invitations", workspaceId]],
    "招待を取り消せませんでした",
    "招待の状態を確かめてください",
    async (invitationId: string) => {
      await api.DELETE("/api/workspaces/{workspaceId}/invitations/{invitationId}", {
        params: { path: { workspaceId, invitationId } },
      });
    },
  );
}

// --- チーム ---

const teamKeys = (workspaceId: string): QueryKey[] => [["teams", workspaceId]];

export function useCreateTeam(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(teamKeys(workspaceId), "チームを作れませんでした", sameName, async (name: string) => {
    const { data } = await api.POST("/api/workspaces/{workspaceId}/teams", {
      params: { path: { workspaceId } },
      body: { name },
    });
    return data;
  });
}

export function useRenameTeam(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    teamKeys(workspaceId),
    "チームの名前を変えられませんでした",
    sameName,
    async ({ teamId, name }: { teamId: string; name: string }): Promise<Team | undefined> => {
      const { data } = await api.PATCH("/api/workspaces/{workspaceId}/teams/{teamId}", {
        params: { path: { workspaceId, teamId } },
        body: { name },
      });
      return data;
    },
  );
}

export function useDeleteTeam(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(teamKeys(workspaceId), "チームを削除できませんでした", "", async (teamId: string) => {
    await api.DELETE("/api/workspaces/{workspaceId}/teams/{teamId}", {
      params: { path: { workspaceId, teamId } },
    });
  });
}

export function useAddTeamMember(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    teamKeys(workspaceId),
    "チームにメンバーを追加できませんでした",
    "",
    async ({ teamId, userId, role = "member" }: { teamId: string; userId: string; role?: TeamRole }) => {
      await api.PUT("/api/workspaces/{workspaceId}/teams/{teamId}/members/{userId}", {
        params: { path: { workspaceId, teamId, userId } },
        body: { role },
      });
    },
  );
}

/** チームのメンバーの役割を変える(チームの管理者にする・外す)。入れるときと同じ PUT members/{userId}。 */
export function useSetTeamRole(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    teamKeys(workspaceId),
    "チームでの役割を変えられませんでした",
    "",
    async ({ teamId, userId, role }: { teamId: string; userId: string; role: TeamRole }) => {
      await api.PUT("/api/workspaces/{workspaceId}/teams/{teamId}/members/{userId}", {
        params: { path: { workspaceId, teamId, userId } },
        body: { role },
      });
    },
  );
}

export function useRemoveTeamMember(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    teamKeys(workspaceId),
    "チームからメンバーを外せませんでした",
    "",
    async ({ teamId, userId }: { teamId: string; userId: string }) => {
      await api.DELETE("/api/workspaces/{workspaceId}/teams/{teamId}/members/{userId}", {
        params: { path: { workspaceId, teamId, userId } },
      });
    },
  );
}

// --- ステータス ---

const statusKeys = (workspaceId: string): QueryKey[] => [["statuses", workspaceId]];

export function useCreateStatus(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    statusKeys(workspaceId),
    "ステータスを追加できませんでした",
    sameName,
    async (body: { name: string; color: string; category: StatusCategory; duplicate: boolean }) => {
      await api.POST("/api/workspaces/{workspaceId}/statuses", { params: { path: { workspaceId } }, body });
    },
  );
}

/** 名前・色・重複扱いの変更。duplicate は必須なので、フォームの値をそのまま載せる。 */
export function useUpdateStatus(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    statusKeys(workspaceId),
    "ステータスを変更できませんでした",
    sameName,
    async ({ status, name, color, duplicate }: { status: Status; name: string; color: string; duplicate: boolean }) => {
      await api.PATCH("/api/workspaces/{workspaceId}/statuses/{statusId}", {
        params: { path: { workspaceId, statusId: status.id } },
        body: { name, color, duplicate },
      });
    },
  );
}

export function useDeleteStatus(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    statusKeys(workspaceId),
    "ステータスを削除できませんでした",
    "使っているタスクがあるか、分類の最後の 1 つです。タスクを別のステータスへ移すか、同じ分類に別のステータスを足してください",
    async (statusId: string) => {
      await api.DELETE("/api/workspaces/{workspaceId}/statuses/{statusId}", {
        params: { path: { workspaceId, statusId } },
      });
    },
  );
}

// 一覧の要素を ids の順に並べる(ids に無い要素は落とす)
export function inIdOrder<T>(items: T[], ids: string[], idOf: (x: T) => string): T[] {
  const byId = new Map(items.map((x) => [idOf(x), x]));
  return ids.flatMap((id) => byId.get(id) ?? []);
}

/**
 * 並べ替え: 一覧を先に並べ替えて見せ、失敗したら戻す。arrange はキャッシュの一覧を ids の順にしたもの。
 * queued なら、返事を待つ間の並べ替えも受け、前の返事の後に順に送る。戻す・取り直すのは最後の 1 件が終わったときだけにし、
 * 先の返事で後の並びが前に戻らないようにする。
 */
export function useReorder<T>(
  queryKey: QueryKey,
  failed: string,
  put: (ids: string[]) => Promise<unknown>,
  arrange: (previous: T[], ids: string[]) => T[],
  queued = false,
) {
  const queryClient = useQueryClient();
  const mutationKey = ["reorder", ...queryKey];
  // 終わりかけの自分も pending に数えられるので、1 なら後に続く並べ替えは無い
  const last = () => queryClient.isMutating({ mutationKey }) <= 1;
  return useMutation({
    mutationKey,
    mutationFn: put,
    scope: queued ? { id: JSON.stringify(mutationKey) } : undefined,
    onMutate: async (ids: string[]) => {
      await queryClient.cancelQueries({ queryKey });
      const previous = queryClient.getQueryData<T[]>(queryKey);
      if (previous !== undefined) {
        queryClient.setQueryData(queryKey, arrange(previous, ids));
      }
      return { previous };
    },
    onError: (error, _ids, context) => {
      if (context?.previous !== undefined && last()) {
        queryClient.setQueryData(queryKey, context.previous);
      }
      showNotice(failedMessage(error, failed, ""));
    },
    onSettled: () => (last() ? queryClient.invalidateQueries({ queryKey }) : undefined),
  });
}

/** 並べ替え(ids はすべてのステータスの ID)。 */
export function useReorderStatuses(workspaceId: string) {
  const { api } = useApp();
  return useReorder<Status>(
    ["statuses", workspaceId],
    "ステータスを並べ替えられませんでした",
    async (ids) => {
      const { data } = await api.PUT("/api/workspaces/{workspaceId}/statuses/order", {
        params: { path: { workspaceId } },
        body: { ids },
      });
      return data;
    },
    (previous, ids) => inIdOrder(previous, ids, (s) => s.id),
  );
}

// --- ラベル ---

const labelKeys = (workspaceId: string): QueryKey[] => [["labels", workspaceId]];

export function useCreateLabel(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    labelKeys(workspaceId),
    "ラベルを作れませんでした",
    sameName,
    async (body: { name: string; color: string }) => {
      await api.POST("/api/workspaces/{workspaceId}/labels", { params: { path: { workspaceId } }, body });
    },
  );
}

export function useUpdateLabel(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    labelKeys(workspaceId),
    "ラベルを変更できませんでした",
    sameName,
    async ({ label, name, color }: { label: Label; name: string; color: string }) => {
      await api.PATCH("/api/workspaces/{workspaceId}/labels/{labelId}", {
        params: { path: { workspaceId, labelId: label.id } },
        body: { name, color },
      });
    },
  );
}

// 付いていたタスクから外れるので、タスクも取り直す
export function useDeleteLabel(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    [...labelKeys(workspaceId), ["tasks", workspaceId], ["task", workspaceId], ["my-tasks", workspaceId]],
    "ラベルを削除できませんでした",
    "",
    async (labelId: string) => {
      await api.DELETE("/api/workspaces/{workspaceId}/labels/{labelId}", {
        params: { path: { workspaceId, labelId } },
      });
    },
  );
}

// --- プロパティ ---

/** ワークスペース共通のプロパティ定義(アーカイブ済みを含めて並び順)。キー `["properties", ws]`。 */
export function useWorkspaceProperties(workspaceId: string): UseQueryResult<Property[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["properties", workspaceId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/properties", {
        params: { path: { workspaceId } },
      });
      if (data === undefined) {
        throw new Error("empty properties response");
      }
      return data;
    },
  });
}

// 共通の定義が変わると、プロジェクトから見た一覧(タスクの表示が使う)も変わる
const workspacePropertyKeys = (workspaceId: string): QueryKey[] => [
  ["properties", workspaceId],
  ["project-properties", workspaceId],
];

export type PropertyUpdate = { id: string; body: PropertyUpdateInput };

export function useCreateWorkspaceProperty(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    workspacePropertyKeys(workspaceId),
    "プロパティを追加できませんでした",
    sameName,
    async (body: PropertyCreateInput) => {
      await api.POST("/api/workspaces/{workspaceId}/properties", { params: { path: { workspaceId } }, body });
    },
  );
}

export function useUpdateWorkspaceProperty(workspaceId: string, failed: string) {
  const { api } = useApp();
  return useSettingsWrite(workspacePropertyKeys(workspaceId), failed, sameName, async ({ id, body }: PropertyUpdate) => {
    await api.PATCH("/api/workspaces/{workspaceId}/properties/{propertyId}", {
      params: { path: { workspaceId, propertyId: id } },
      body,
    });
  });
}

/** 共通の定義の並べ替え(ids はアーカイブ済みを含むすべての共通の定義の ID)。 */
export function useReorderWorkspaceProperties(workspaceId: string) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  return useReorder<Property>(
    ["properties", workspaceId],
    "プロパティを並べ替えられませんでした",
    async (ids) => {
      const { data } = await api.PUT("/api/workspaces/{workspaceId}/properties/order", {
        params: { path: { workspaceId } },
        body: { ids },
      });
      await queryClient.invalidateQueries({ queryKey: ["project-properties", workspaceId] });
      return data;
    },
    (previous, ids) => inIdOrder(previous, ids, (p) => p.id),
  );
}

const projectPropertyKeys = (workspaceId: string, projectId: string): QueryKey[] => [
  ["project-properties", workspaceId, projectId],
];

/** 専用の定義の並べ替え(ids はアーカイブ済みを含むそのプロジェクトのすべての専用の定義の ID)。共通の定義は前に残す。 */
export function useReorderProjectProperties(workspaceId: string, projectId: string) {
  const { api } = useApp();
  return useReorder<ProjectProperty>(
    ["project-properties", workspaceId, projectId],
    "プロパティを並べ替えられませんでした",
    async (ids) => {
      const { data } = await api.PUT("/api/workspaces/{workspaceId}/projects/{projectId}/properties/order", {
        params: { path: { workspaceId, projectId } },
        body: { ids },
      });
      return data;
    },
    (previous, ids) => [
      ...previous.filter((p) => !p.property.projectOnly),
      ...inIdOrder(previous, ids, (p) => p.property.id),
    ],
  );
}

export function useUpdateProjectOnlyProperty(workspaceId: string, projectId: string, failed: string) {
  const { api } = useApp();
  return useSettingsWrite(
    projectPropertyKeys(workspaceId, projectId),
    failed,
    sameName,
    async ({ id, body }: PropertyUpdate) => {
      await api.PATCH("/api/workspaces/{workspaceId}/projects/{projectId}/properties/{propertyId}", {
        params: { path: { workspaceId, projectId, propertyId: id } },
        body,
      });
    },
  );
}

// --- GitHub 連携 ---

export type GitHubIntegration = components["schemas"]["GitHubIntegration"];

/** GitHub 連携(有効か・管理できるか・結んだインストール)。無効なら GitHub の節を出さない。キー `["github", ws]`。 */
export function useGithubIntegration(workspaceId: string): UseQueryResult<GitHubIntegration> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["github", workspaceId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/github", {
        params: { path: { workspaceId } },
      });
      if (data === undefined) {
        throw new Error("empty github response");
      }
      return data;
    },
  });
}

export type GitHubAppManifestInput = components["schemas"]["GitHubAppManifestInput"];

/**
 * GitHub の App の作成の画面へ Manifest を POST する(隠したフォームを作って送る。ページは GitHub へ移る)。
 * jsdom はフォームの送信を持たないので、テストと Story では差し替える。
 */
export function submitManifest(url: string, manifest: string): void {
  const form = document.createElement("form");
  form.method = "post";
  form.action = url;
  form.hidden = true;
  const input = document.createElement("input");
  input.type = "hidden";
  input.name = "manifest";
  input.value = manifest;
  form.append(input);
  document.body.append(form);
  form.submit();
}

/** App の作成を始める: Manifest と送り先(state つき)を受け取る。送るのは呼ぶ側(submitManifest)。 */
export function useStartGithubApp(workspaceId: string) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: GitHubAppManifestInput) => {
      const { data } = await api.POST("/api/workspaces/{workspaceId}/github/app-manifest", {
        params: { path: { workspaceId } },
        body,
      });
      if (data === undefined) {
        throw new Error("empty github app manifest response");
      }
      return data;
    },
    onError: (error) => {
      showNotice(
        failedMessage(error, "GitHub App の作成を始められませんでした", "このワークスペースにはすでに GitHub App があります"),
      );
      // 別のタブで登録済み(409)などなら、今の様子に描き直す
      void queryClient.invalidateQueries({ queryKey: ["github", workspaceId] });
    },
  });
}

/** GitHub から戻った code・state を App の登録に変える。成功したら、そのワークスペースの連携を取り直す。 */
export function useCompleteGithubApp() {
  const { api } = useApp();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (body: { code: string; state: string }) => {
      const { data } = await api.POST("/api/github/app-manifests/conversions", { body });
      if (data === undefined) {
        throw new Error("empty github app conversion response");
      }
      return data;
    },
    onSuccess: ({ workspaceId }) => queryClient.invalidateQueries({ queryKey: ["github", workspaceId] }),
  });
}

/** App の登録を消す(GitHub の App は残る)。インストールも消えるので、連携を取り直す。 */
export function useDeleteGithubApp(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite([["github", workspaceId]], "App の登録を消せませんでした", "", async () => {
    try {
      await api.DELETE("/api/workspaces/{workspaceId}/github/app", { params: { path: { workspaceId } } });
    } catch (error) {
      // 404 は別の画面ですでに消されたもの。消せたときと同じく、連携を取り直してダイアログを閉じる
      if (!(error instanceof ApiError && error.status === 404)) throw error;
    }
  });
}

/** レビュー用の App の作成を始める(変数は App の名前)。useStartGithubApp と同じく、送るのは呼ぶ側。 */
export function useStartReviewerApp(workspaceId: string) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (name: string) => {
      const { data } = await api.POST("/api/workspaces/{workspaceId}/github/reviewer-app-manifest", {
        params: { path: { workspaceId } },
        body: { name },
      });
      if (data === undefined) {
        throw new Error("empty github reviewer app manifest response");
      }
      return data;
    },
    onError: (error) => {
      showNotice(
        failedMessage(
          error,
          "レビュー用の App の作成を始められませんでした",
          "このワークスペースにはすでにレビュー用の App があります",
        ),
      );
      // 別のタブで登録済み(409)などなら、今の様子に描き直す
      void queryClient.invalidateQueries({ queryKey: ["github", workspaceId] });
    },
  });
}

/** レビュー用の App の登録を消す(実装用の App と、GitHub の App は残る)。 */
export function useDeleteReviewerApp(workspaceId: string) {
  const { api } = useApp();
  // 登録が無くなるとレビュー役を選べなくなるので、自動レビューの設定も取り直す
  return useSettingsWrite(
    [["github", workspaceId], ["agent-review-settings", workspaceId]],
    "レビュー用の App の登録を消せませんでした",
    "",
    async () => {
      try {
        await api.DELETE("/api/workspaces/{workspaceId}/github/reviewer-app", { params: { path: { workspaceId } } });
      } catch (error) {
        // 404 は別の画面ですでに消されたもの。消せたときと同じく、連携を取り直してダイアログを閉じる
        if (!(error instanceof ApiError && error.status === 404)) throw error;
      }
    },
  );
}

export type GitHubAppPurpose = "implementer" | "reviewer";
export type GitHubExistingAppInput = components["schemas"]["GitHubExistingAppInput"];

/**
 * 既存の App を App ID と秘密鍵で登録する(実装用かレビュー用)。成功したら連携を取り直す。
 * レビュー用ならレビュー役を選べるようになるので、自動レビューの設定も取り直す。
 */
export function useRegisterExistingApp(workspaceId: string, purpose: GitHubAppPurpose) {
  const { api } = useApp();
  const keys: QueryKey[] =
    purpose === "reviewer" ? [["github", workspaceId], ["agent-review-settings", workspaceId]] : [["github", workspaceId]];
  return useSettingsWrite(
    keys,
    "App を登録できませんでした",
    // 409 は、その App がどこかに登録済みか、このワークスペースにその用途の App があるとき(サーバの文では見分けられない)
    "この App はすでに登録されているか、このワークスペースにはすでに App があります。画面を開き直してください",
    async (body: GitHubExistingAppInput) => {
      const init = { params: { path: { workspaceId } }, body };
      if (purpose === "reviewer") {
        await api.POST("/api/workspaces/{workspaceId}/github/reviewer-app", init);
      } else {
        await api.POST("/api/workspaces/{workspaceId}/github/app", init);
      }
    },
  );
}

/**
 * App の秘密鍵を入れ替える(変数は新しい鍵の PEM)。入れ替えた App を返す(サーバが GitHub の今のスラッグ・名前を取り込む)。
 * 登録はそのままで、名前などが変わっていれば連携に出るので取り直す。
 */
export function useRotateAppKey(workspaceId: string, purpose: GitHubAppPurpose) {
  const { api } = useApp();
  // 409 は、入れ替えの間に別の画面で登録が消された・登録し直されたとき
  return useSettingsWrite(
    [["github", workspaceId]],
    "鍵を入れ替えられませんでした",
    "App の登録が変わりました。画面を開き直してください",
    async (privateKey: string): Promise<components["schemas"]["GitHubApp"]> => {
      const init = { params: { path: { workspaceId } }, body: { privateKey } };
      const { data } =
        purpose === "reviewer"
          ? await api.PUT("/api/workspaces/{workspaceId}/github/reviewer-app/private-key", init)
          : await api.PUT("/api/workspaces/{workspaceId}/github/app/private-key", init);
      if (data === undefined) {
        throw new Error("empty github app private key response");
      }
      return data;
    },
  );
}

const addReviewAppFailed = "App を追加できませんでした";
const reviewAppExists = "この App はすでに追加されています";

// 400 は名前の間違いか、App がまだ組織に入っていないとき。ほかの失敗(GitHub に届かないなど)は名前のせいにしない
function addReviewAppMessage(error: unknown): string {
  const status = error instanceof ApiError ? error.status : undefined;
  if (status === 400) return `${addReviewAppFailed}。名前と、App を組織に入れてあることを確かめてください`;
  if (status === 409) return reviewAppExists;
  return addReviewAppFailed;
}

/** エージェントがレビューを読んでよい App を足す(変数は github.com/apps/ の後ろの名前)。 */
export function useAddReviewApp(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    [["github", workspaceId]],
    addReviewAppFailed,
    reviewAppExists,
    async (slug: string) => {
      await api.POST("/api/workspaces/{workspaceId}/github/review-apps", {
        params: { path: { workspaceId } },
        body: { slug },
      });
    },
    addReviewAppMessage,
  );
}

/** エージェントがレビューを読んでよい App を外す(変数は Bot の userId)。 */
export function useRemoveReviewApp(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite([["github", workspaceId]], "App を外せませんでした", "", async (userId: number) => {
    try {
      await api.DELETE("/api/workspaces/{workspaceId}/github/review-apps/{userId}", {
        params: { path: { workspaceId, userId } },
      });
    } catch (error) {
      // 404 は別の画面ですでに外されたもの。外せたときと同じく、連携を取り直す
      if (!(error instanceof ApiError && error.status === 404)) throw error;
    }
  });
}

// --- エージェント ---

export type AgentList = components["schemas"]["AgentList"];
export type AgentCreateInput = components["schemas"]["AgentCreate"];
export type AgentUpdateInput = components["schemas"]["AgentUpdate"];

/** エージェントの一覧(有効か・管理できるか)。キー `["agents", ws]`。enabled が false なら読まない。 */
export function useAgents(workspaceId: string, enabled = true): UseQueryResult<AgentList> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["agents", workspaceId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/agents", {
        params: { path: { workspaceId } },
      });
      if (data === undefined) {
        throw new Error("empty agents response");
      }
      return data;
    },
    enabled,
  });
}

export type AgentSettings = components["schemas"]["AgentSettings"];

/** run ごとのトークンの上限・同時実行数・月の予算と今月の使用量(と変えられるか)。キー `["agent-settings", ws]`。 */
export function useAgentSettings(workspaceId: string): UseQueryResult<AgentSettings> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["agent-settings", workspaceId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/agent-settings", {
        params: { path: { workspaceId } },
      });
      if (data === undefined) {
        throw new Error("empty agent settings response");
      }
      return data;
    },
  });
}

export type AgentUsageReport = components["schemas"]["AgentUsageReport"];

/**
 * 1 か月のトークンの使用量の集計。month("2026-12" の形)を省くと今月。キー `["agent-usage", ws, month ?? "current"]`。
 * run の変化のイベントは 1 手ごとに届くので、それでは取り直さない(今月の使用量を持つ agent-settings と同じ)。
 */
export function useAgentUsage(workspaceId: string, month?: string): UseQueryResult<AgentUsageReport> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["agent-usage", workspaceId, month ?? "current"],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/agent-usage", {
        params: { path: { workspaceId }, query: { month } },
      });
      if (data === undefined) {
        throw new Error("empty agent usage response");
      }
      return data;
    },
  });
}

/** run ごとのトークンの上限・同時実行数・月の予算を変える(3 つとも送る)。 */
export function useUpdateAgentSettings(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    [["agent-settings", workspaceId]],
    "エージェントの設定を変更できませんでした",
    "他の人が先に変更しました。画面を開き直してください",
    async (body: components["schemas"]["AgentSettingsUpdate"]) => {
      await api.PUT("/api/workspaces/{workspaceId}/agent-settings", {
        params: { path: { workspaceId } },
        body,
      });
    },
  );
}

// エージェントはメンバーでもあるので、書いたらメンバーとメンションの候補(プロジェクトごとのキーの前の部分)も取り直す
// プロジェクトの参加者にエージェントが出るので、プロジェクト(["project", ws, id])とその一覧も取り直す
// レビュー役のエージェントを消すと「なし」に戻るので、自動レビューの設定も取り直す
// 自動修正に選んだエージェントを消すと設定がオフになるので、プロジェクトごとの自動修正の設定(キーの前の部分)も取り直す
const agentKeys = (workspaceId: string): QueryKey[] => [
  ["agents", workspaceId],
  ["agent-review-settings", workspaceId],
  ["autofix-settings", workspaceId],
  ["members", workspaceId],
  ["mention-candidates", workspaceId],
  ["project", workspaceId],
  ["projects", workspaceId],
];

export type AgentReviewSettings = components["schemas"]["AgentReviewSettings"];

/** 自動レビューのレビュー役と行数の上限(と変えられるか)。キー `["agent-review-settings", ws]`。enabled が false なら読まない。 */
export function useAgentReviewSettings(workspaceId: string, enabled = true): UseQueryResult<AgentReviewSettings> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["agent-review-settings", workspaceId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/agent-review-settings", {
        params: { path: { workspaceId } },
      });
      if (data === undefined) {
        throw new Error("empty agent review settings response");
      }
      return data;
    },
    enabled,
  });
}

/** 自動レビューの設定を変える(レビュー役を省くと「なし」)。 */
export function useUpdateAgentReviewSettings(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    [["agent-review-settings", workspaceId]],
    "自動レビューの設定を変更できませんでした",
    "他の人が先に変更しました。画面を開き直してください",
    async (body: components["schemas"]["AgentReviewSettingsUpdate"]) => {
      await api.PUT("/api/workspaces/{workspaceId}/agent-review-settings", {
        params: { path: { workspaceId } },
        body,
      });
    },
  );
}

export function useCreateAgent(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    agentKeys(workspaceId),
    "エージェントを作れませんでした",
    "同じ名前のエージェントが無いか確かめてください",
    async (body: AgentCreateInput) => {
      await api.POST("/api/workspaces/{workspaceId}/agents", { params: { path: { workspaceId } }, body });
    },
  );
}

export function useUpdateAgent(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    agentKeys(workspaceId),
    "エージェントを変更できませんでした",
    "エージェントの状態を確かめてください",
    async ({ agentId, body }: { agentId: string; body: AgentUpdateInput }) => {
      await api.PATCH("/api/workspaces/{workspaceId}/agents/{agentId}", {
        params: { path: { workspaceId, agentId } },
        body,
      });
    },
  );
}

export function useDeleteAgent(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    agentKeys(workspaceId),
    "エージェントを削除できませんでした",
    "エージェントの状態を確かめてください",
    async (agentId: string) => {
      await api.DELETE("/api/workspaces/{workspaceId}/agents/{agentId}", {
        params: { path: { workspaceId, agentId } },
      });
    },
  );
}

// --- サービスアカウント ---

// メンバーの一覧(候補や名前)にも出るので、一緒に取り直す
const serviceAccountKeys = (workspaceId: string): QueryKey[] => [
  ["service-accounts", workspaceId],
  ["members", workspaceId],
];

// 使えない名前(409)はダイアログの名前の欄に出すので、通知しない
const serviceAccountMessage = (failed: string) => (error: unknown) =>
  error instanceof ApiError && error.status === 409 ? undefined : failedMessage(error, failed, sameName);

export function useCreateServiceAccount(workspaceId: string) {
  const { api } = useApp();
  const failed = "サービスアカウントを作れませんでした";
  return useSettingsWrite(
    serviceAccountKeys(workspaceId),
    failed,
    sameName,
    async (body: components["schemas"]["ServiceAccountCreate"]) => {
      await api.POST("/api/workspaces/{workspaceId}/service-accounts", { params: { path: { workspaceId } }, body });
    },
    serviceAccountMessage(failed),
  );
}

export function useUpdateServiceAccount(workspaceId: string) {
  const { api } = useApp();
  const failed = "サービスアカウントを変更できませんでした";
  return useSettingsWrite(
    serviceAccountKeys(workspaceId),
    failed,
    sameName,
    async (vars: { serviceAccountId: string; body: components["schemas"]["ServiceAccountUpdate"] }) => {
      await api.PATCH("/api/workspaces/{workspaceId}/service-accounts/{serviceAccountId}", {
        params: { path: { workspaceId, serviceAccountId: vars.serviceAccountId } },
        body: vars.body,
      });
    },
    serviceAccountMessage(failed),
  );
}

/** 削除するとプロジェクトの参加者からも外れるので、プロジェクトも取り直す。 */
export function useDeleteServiceAccount(workspaceId: string) {
  const { api } = useApp();
  return useSettingsWrite(
    [...serviceAccountKeys(workspaceId), ["projects", workspaceId]],
    "サービスアカウントを削除できませんでした",
    "サービスアカウントの状態を確かめてください",
    async (serviceAccountId: string) => {
      await api.DELETE("/api/workspaces/{workspaceId}/service-accounts/{serviceAccountId}", {
        params: { path: { workspaceId, serviceAccountId } },
      });
    },
  );
}
