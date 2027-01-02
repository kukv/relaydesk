import { ApiError } from "../api/client";
import type { components } from "../api/schema.gen";
import type { FakeRoutes } from "./fakeApi";
import { agentRoutes } from "./agentRoutes";
import { githubRoutes } from "./githubRoutes";
import { ruleRoutes } from "./ruleRoutes";
import {
  sampleLabels,
  sampleMembers,
  sampleProperties,
  sampleServiceAccounts,
  sampleStatuses,
  sampleTeams,
  sampleWorkspace,
} from "./samples";

type Schemas = components["schemas"];
type Params = { params: { path: Record<string, string> }; body?: unknown };

const [hanako] = sampleMembers;

// 招待: 未処理・期限切れ・承認済み・取り消し済み(作成順)
export const sampleInvitations: Schemas["Invitation"][] = [
  {
    id: "00000000-0000-4000-8000-000000000701",
    email: "kato@example.test",
    invitedBy: hanako.principal.id,
    expiresAt: "2026-12-13T09:00:00Z",
    status: "pending",
  },
  {
    id: "00000000-0000-4000-8000-000000000702",
    email: "ito@example.test",
    invitedBy: hanako.principal.id,
    expiresAt: "2026-12-01T09:00:00Z",
    status: "expired",
  },
  {
    id: "00000000-0000-4000-8000-000000000703",
    email: "suzuki@example.test",
    invitedBy: hanako.principal.id,
    expiresAt: "2026-11-20T09:00:00Z",
    status: "accepted",
  },
  {
    id: "00000000-0000-4000-8000-000000000704",
    email: "old@example.test",
    invitedBy: hanako.principal.id,
    expiresAt: "2026-11-10T09:00:00Z",
    status: "revoked",
  },
];

const body = <T>(init: unknown) => (init as Params).body as T;
const path = (init: unknown) => (init as Params).params.path;

/**
 * ワークスペースの設定の画面の偽の API。書き込みは state を変えるので、取り直すと結果が出る。
 * me はログイン中の利用者(既定は sampleMembers[0] = admin)。role で その人のロールを変えられる。
 */
export function settingsRoutes(
  opts: {
    me?: Schemas["Member"];
    role?: Schemas["WorkspaceRole"];
    teams?: Schemas["Team"][];
    invitations?: Schemas["Invitation"][];
    properties?: Schemas["Property"][];
    github?: Parameters<typeof githubRoutes>[0];
    // メンバーの最後に足すサービスアカウント
    serviceAccount?: Schemas["Member"];
    // 管理者が作ったサービスアカウント(削除済みも含む)
    serviceAccounts?: Schemas["ServiceAccount"][];
  } = {},
) {
  const me = opts.me ?? hanako;
  const state = {
    workspace: { ...sampleWorkspace },
    members: [
      ...sampleMembers.map((m) =>
        m.principal.id === me.principal.id ? { ...m, role: opts.role ?? m.role } : { ...m },
      ),
      ...(opts.serviceAccount === undefined ? [] : [opts.serviceAccount]),
    ],
    serviceAccounts: structuredClone(opts.serviceAccounts ?? sampleServiceAccounts),
    invitations: [...(opts.invitations ?? sampleInvitations)],
    teams: structuredClone(opts.teams ?? sampleTeams),
    statuses: [...sampleStatuses],
    labels: [...sampleLabels],
    properties: structuredClone(opts.properties ?? sampleProperties),
  };
  let seq = 0;
  const newId = (prefix: string) => `${prefix}-${++seq}`;
  const team = (init: unknown) => {
    const found = state.teams.find((t) => t.id === path(init).teamId);
    if (found === undefined) throw new ApiError(404, "not_found", "team not found");
    return found;
  };

  const serviceAccount = (init: unknown) => {
    const found = state.serviceAccounts.find((a) => a.id === path(init).serviceAccountId && !a.deleted);
    if (found === undefined) throw new ApiError(404, "not_found", "service account not found");
    return found;
  };
  // サーバと同じく、今いるサービスアカウントと同じ名前は 409
  const requireFreeName = (name: string | undefined, self?: string) => {
    if (state.serviceAccounts.some((a) => !a.deleted && a.id !== self && a.name === name)) {
      throw new ApiError(409, "conflict", "service account name already exists");
    }
  };

  // 設定のルールの節
  const rules = ruleRoutes({ canEditWorkspace: (opts.role ?? me.role) === "admin" });
  // 設定の GitHub 連携の節
  const github = githubRoutes({ canManage: (opts.role ?? me.role) === "admin", ...opts.github }).routes;
  // 設定のエージェントの節
  const agents = agentRoutes({ canManage: (opts.role ?? me.role) === "admin" }).routes;
  const routes: FakeRoutes = {
    POST: {
      ...rules.POST,
      ...agents.POST,
      ...github.POST,
      "/api/session": () => ({
        data: { id: me.principal.id, displayName: me.displayName, emailVerified: true, systemAdmin: false },
      }),
      "/api/workspaces/{workspaceId}/service-accounts": (init) => {
        const input = body<Schemas["ServiceAccountCreate"]>(init);
        requireFreeName(input.name);
        const created = { description: "", ...input, id: newId("service-account"), deleted: false };
        state.serviceAccounts.push(created);
        return { data: created };
      },
      "/api/workspaces/{workspaceId}/invitations": (init) => {
        const invitation: Schemas["Invitation"] = {
          id: newId("invitation"),
          email: body<{ email: string }>(init).email,
          invitedBy: me.principal.id,
          expiresAt: "2026-12-13T09:00:00Z",
          status: "pending",
        };
        state.invitations.push(invitation);
        return { data: invitation };
      },
      "/api/workspaces/{workspaceId}/invitations/{invitationId}/resend": (init) => {
        const i = state.invitations.findIndex((x) => x.id === path(init).invitationId);
        state.invitations[i] = { ...state.invitations[i], status: "pending", expiresAt: "2026-12-14T09:00:00Z" };
        return { data: state.invitations[i] };
      },
      "/api/workspaces/{workspaceId}/teams": (init) => {
        const created: Schemas["Team"] = {
          id: newId("team"),
          name: body<{ name: string }>(init).name,
          members: [{ userId: me.principal.id, displayName: me.displayName, role: "admin" }],
        };
        state.teams.push(created);
        return { data: created };
      },
      "/api/workspaces/{workspaceId}/statuses": (init) => {
        const input = body<{ name: string; color: string; category: Schemas["StatusCategory"]; duplicate?: boolean }>(init);
        const created: Schemas["Status"] = {
          ...input,
          duplicate: input.duplicate ?? false,
          id: newId("status"),
          position: state.statuses.length,
        };
        state.statuses.push(created);
        return { data: created };
      },
      "/api/workspaces/{workspaceId}/labels": (init) => {
        const created = { ...body<Schemas["LabelInput"]>(init), id: newId("label") };
        state.labels.push(created);
        return { data: created };
      },
      "/api/workspaces/{workspaceId}/properties": (init) => {
        const input = body<Schemas["PropertyCreateInput"]>(init);
        const created: Schemas["Property"] = {
          id: newId("property"),
          name: input.name,
          type: input.type,
          options: (input.options ?? []).map((o) => ({ id: newId("option"), archived: false, ...o })),
          position: state.properties.length,
          archived: false,
          projectOnly: false,
        };
        state.properties.push(created);
        return { data: created };
      },
    },
    GET: {
      ...rules.GET,
      ...github.GET,
      ...agents.GET,
      "/api/workspaces/{workspaceId}": () => ({ data: state.workspace }),
      "/api/workspaces/{workspaceId}/members": () => ({ data: state.members }),
      "/api/workspaces/{workspaceId}/service-accounts": () => ({ data: state.serviceAccounts }),
      "/api/workspaces/{workspaceId}/invitations": () => {
        if (state.members.find((m) => m.principal.id === me.principal.id)?.role !== "admin") {
          throw new ApiError(403, "forbidden", "admin only");
        }
        return { data: state.invitations };
      },
      "/api/workspaces/{workspaceId}/teams": () => ({ data: state.teams }),
      "/api/workspaces/{workspaceId}/statuses": () => ({ data: state.statuses }),
      "/api/workspaces/{workspaceId}/labels": () => ({ data: state.labels }),
      "/api/workspaces/{workspaceId}/properties": () => ({ data: state.properties }),
    },
    PATCH: {
      ...agents.PATCH,
      ...rules.PATCH,
      "/api/workspaces/{workspaceId}": (init) => {
        state.workspace = { ...state.workspace, ...body<object>(init) };
        return { data: state.workspace };
      },
      "/api/workspaces/{workspaceId}/service-accounts/{serviceAccountId}": (init) => {
        const found = serviceAccount(init);
        const input = body<Schemas["ServiceAccountUpdate"]>(init);
        requireFreeName(input.name, found.id);
        return { data: Object.assign(found, input) };
      },
      "/api/workspaces/{workspaceId}/members/{principalId}": (init) => {
        const i = state.members.findIndex((m) => m.principal.id === path(init).principalId);
        state.members[i] = { ...state.members[i], ...body<object>(init) };
        return { data: state.members[i] };
      },
      "/api/workspaces/{workspaceId}/teams/{teamId}": (init) => {
        const t = team(init);
        t.name = body<{ name: string }>(init).name;
        return { data: t };
      },
      "/api/workspaces/{workspaceId}/statuses/{statusId}": (init) => {
        const i = state.statuses.findIndex((s) => s.id === path(init).statusId);
        state.statuses[i] = { ...state.statuses[i], ...body<object>(init) };
        return { data: state.statuses[i] };
      },
      "/api/workspaces/{workspaceId}/labels/{labelId}": (init) => {
        const i = state.labels.findIndex((l) => l.id === path(init).labelId);
        state.labels[i] = { ...state.labels[i], ...body<object>(init) };
        return { data: state.labels[i] };
      },
      "/api/workspaces/{workspaceId}/properties/{propertyId}": (init) => {
        const i = state.properties.findIndex((p) => p.id === path(init).propertyId);
        const input = body<Schemas["PropertyUpdateInput"]>(init);
        state.properties[i] = {
          ...state.properties[i],
          name: input.name,
          archived: input.archived,
          options: (input.options ?? state.properties[i].options).map((o) => ({
            archived: false,
            ...o,
            id: o.id ?? newId("option"),
          })),
        };
        return { data: state.properties[i] };
      },
    },
    PUT: {
      ...agents.PUT,
      ...rules.PUT,
      "/api/workspaces/{workspaceId}/teams/{teamId}/members/{userId}": (init) => {
        const t = team(init);
        const { userId } = path(init);
        const member = state.members.find((m) => m.principal.id === userId);
        t.members = [
          ...t.members.filter((m) => m.userId !== userId),
          { userId, displayName: member?.displayName ?? "", role: body<{ role: Schemas["TeamRole"] }>(init).role },
        ];
        return { data: t };
      },
      "/api/workspaces/{workspaceId}/statuses/order": (init) => {
        const { ids } = body<{ ids: string[] }>(init);
        state.statuses = ids.map((id, position) => ({ ...state.statuses.find((s) => s.id === id)!, position }));
        return { data: state.statuses };
      },
      "/api/workspaces/{workspaceId}/properties/order": (init) => {
        const { ids } = body<{ ids: string[] }>(init);
        state.properties = ids.map((id, position) => ({ ...state.properties.find((p) => p.id === id)!, position }));
        return { data: state.properties };
      },
    },
    DELETE: {
      ...rules.DELETE,
      ...github.DELETE,
      ...agents.DELETE,
      "/api/workspaces/{workspaceId}/service-accounts/{serviceAccountId}": (init) => {
        serviceAccount(init).deleted = true;
        return {};
      },
      "/api/workspaces/{workspaceId}/members/{principalId}": (init) => {
        state.members = state.members.filter((m) => m.principal.id !== path(init).principalId);
        return {};
      },
      "/api/workspaces/{workspaceId}/invitations/{invitationId}": (init) => {
        const i = state.invitations.findIndex((x) => x.id === path(init).invitationId);
        state.invitations[i] = { ...state.invitations[i], status: "revoked" };
        return {};
      },
      "/api/workspaces/{workspaceId}/teams/{teamId}": (init) => {
        state.teams = state.teams.filter((t) => t.id !== path(init).teamId);
        return {};
      },
      "/api/workspaces/{workspaceId}/teams/{teamId}/members/{userId}": (init) => {
        const t = team(init);
        t.members = t.members.filter((m) => m.userId !== path(init).userId);
        return {};
      },
      "/api/workspaces/{workspaceId}/statuses/{statusId}": (init) => {
        state.statuses = state.statuses.filter((s) => s.id !== path(init).statusId);
        return {};
      },
      "/api/workspaces/{workspaceId}/labels/{labelId}": (init) => {
        state.labels = state.labels.filter((l) => l.id !== path(init).labelId);
        return {};
      },
    },
  };
  return { routes, state };
}
