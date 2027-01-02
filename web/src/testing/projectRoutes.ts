import { ApiError } from "../api/client";
import type { components } from "../api/schema.gen";
import type { FakeRoutes } from "./fakeApi";
import { githubRoutes } from "./githubRoutes";
import { ruleRoutes } from "./ruleRoutes";
import {
  sampleGithubIssues,
  sampleGithubRepositories,
  sampleLabels,
  sampleMembers,
  sampleMilestones,
  sampleProject,
  sampleProperties,
  sampleStatuses,
  sampleTasks,
  sampleTeams,
  summarize,
} from "./samples";

type Schemas = components["schemas"];

type Params = { params: { path: Record<string, string> }; body?: unknown };

// プロジェクト専用のプロパティ(選択肢を持つ単一選択)
export const sampleProjectOnlyProperty: Schemas["Property"] = {
  id: "00000000-0000-4000-8000-000000000d11",
  name: "対象の画面",
  type: "single_select",
  options: [{ id: "00000000-0000-4000-8000-000000000e11", name: "ログイン", color: "#2563eb", archived: false }],
  position: 0,
  archived: false,
  projectOnly: true,
};

// プロジェクトの画面(枠と各タブ)の Story 用の偽の API。プロパティは優先度と見積もりを選んだ状態。
// PATCH・POST・PUT は受けた内容をそのまま返す(取り直しで元の値に戻る)。DELETE は何も返さない(204)
export function projectRoutes(
  opts: {
    myRole?: Schemas["ProjectRole"];
    tasks?: Schemas["Task"][];
    project?: Partial<Schemas["Project"]>;
    github?: Parameters<typeof githubRoutes>[0];
    // ワークスペースのメンバーに足すエージェント(参加者の候補になる)
    agents?: Schemas["Agent"][];
    // 登録済みの作業するリポジトリ(POST・PATCH・DELETE で変わり、取り直しに効く)
    workRepositories?: Schemas["WorkRepository"][];
    // 登録の候補(GitHub App が入っているリポジトリ)
    githubRepositories?: Schemas["GithubRepository"][];
    // 取り込みの候補の Issue(作業するリポジトリごとに同じ一覧を返す)
    issues?: Schemas["GitHubIssue"][];
    // 自動修正の設定(省くとオフ。PUT で変わり、取り直しに効く)
    autofix?: Partial<Schemas["AutofixSettings"]>;
    // ワークスペースのメンバーに足すサービスアカウント(メンバーの一覧にだけ出る)
    serviceAccount?: Schemas["Member"];
    // 管理者が作ったサービスアカウントの一覧(削除済みも含む。過去の名前の表示に使う)
    serviceAccounts?: Schemas["ServiceAccount"][];
  } = {},
): FakeRoutes {
  const [priority, estimate, archived] = sampleProperties;
  const project: Schemas["Project"] = {
    ...sampleProject,
    ...opts.project,
    myRole: opts.myRole ?? opts.project?.myRole ?? sampleProject.myRole,
  };
  const members: Schemas["Member"][] = [
    ...sampleMembers,
    ...(opts.agents ?? []).map((a) => ({
      principal: { kind: "agent" as const, id: a.id },
      displayName: a.displayName,
      role: "member" as const,
      serviceAccount: false,
      automation: false,
    })),
    ...(opts.serviceAccount === undefined ? [] : [opts.serviceAccount]),
  ];
  let autofix: Schemas["AutofixSettings"] = { enabled: false, canManage: true, warnings: [], ...opts.autofix };
  const repos = structuredClone(opts.workRepositories ?? []);
  // 選んだ共通の定義(PUT で変わり、取り直しにも効く)
  let selectedIds = [priority.id, estimate.id];
  const projectProperties = (): Schemas["ProjectProperty"][] => [
    ...[priority, estimate, archived].map((p) => ({ property: p, selected: selectedIds.includes(p.id) })),
    { property: sampleProjectOnlyProperty, selected: false },
  ];
  const found = (init: unknown) => {
    if ((init as Params).params.path.projectId !== project.id) {
      throw new ApiError(404, "not_found", "project not found");
    }
    return project;
  };
  // ルール(ワークフロータブ・タスクの履歴の行為者の名前)
  const rules = ruleRoutes({ canEditProject: project.myRole === "owner" });
  // GitHub 連携の様子
  const github = githubRoutes(opts.github).routes;
  return {
    GET: {
      ...rules.GET,
      ...github.GET,
      "/api/workspaces/{workspaceId}/projects": () => ({ data: [project] }),
      "/api/workspaces/{workspaceId}/projects/{projectId}": (init) => ({ data: found(init) }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/tasks": () => ({ data: summarize(opts.tasks ?? sampleTasks) }),
      "/api/workspaces/{workspaceId}/statuses": () => ({ data: sampleStatuses }),
      "/api/workspaces/{workspaceId}/members": () => ({ data: members }),
      "/api/workspaces/{workspaceId}/service-accounts": () => ({ data: opts.serviceAccounts ?? [] }),
      "/api/workspaces/{workspaceId}/github/repositories": () => ({
        data: opts.githubRepositories ?? sampleGithubRepositories,
      }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/work-repositories": () => ({ data: repos }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/work-repositories/{repositoryId}/issues": () => ({
        data: opts.issues ?? sampleGithubIssues,
      }),
      "/api/workspaces/{workspaceId}/teams": () => ({ data: sampleTeams }),
      // サーバと同じく、サービスアカウントはメンションの候補に出さない
      "/api/workspaces/{workspaceId}/projects/{projectId}/mention-candidates": () => ({
        data: { members: members.filter((m) => !m.serviceAccount), teams: sampleTeams },
      }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/autofix-settings": () => ({ data: autofix }),
      "/api/workspaces/{workspaceId}/labels": () => ({ data: sampleLabels }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/milestones": () => ({ data: sampleMilestones }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/properties": () => ({ data: projectProperties() }),
    },
    PUT: {
      ...rules.PUT,
      "/api/workspaces/{workspaceId}/projects/{projectId}/owner": (init) => {
        const { userId } = (init as Params).body as { userId: string };
        return { data: { ...project, ownerId: userId } };
      },
      "/api/workspaces/{workspaceId}/projects/{projectId}/participants/{kind}/{participantId}": (init) => {
        const { kind, participantId } = (init as Params).params.path;
        return {
          data: { ...project, participants: [...project.participants, { kind, id: participantId }] },
        };
      },
      "/api/workspaces/{workspaceId}/projects/{projectId}/properties/selection": (init) => {
        selectedIds = ((init as Params).body as { ids: string[] }).ids;
        return { data: projectProperties() };
      },
      "/api/workspaces/{workspaceId}/projects/{projectId}/properties/order": () => ({ data: projectProperties() }),
      // オフは選んでいた値を残す。オンにした時刻は固定の値にする
      "/api/workspaces/{workspaceId}/projects/{projectId}/autofix-settings": (init) => {
        const body = (init as Params).body as Schemas["AutofixSettingsUpdate"];
        autofix = body.enabled
          ? { ...autofix, ...body, enabledAt: autofix.enabledAt ?? "2026-12-19T10:00:00Z", warnings: [] }
          : { ...autofix, enabled: false, warnings: [] };
        return { data: autofix };
      },
    },
    DELETE: {
      ...rules.DELETE,
      "/api/workspaces/{workspaceId}/projects/{projectId}/participants/{kind}/{participantId}": () => ({}),
      "/api/workspaces/{workspaceId}/projects/{projectId}/milestones/{milestoneId}": () => ({}),
      "/api/workspaces/{workspaceId}/projects/{projectId}/work-repositories/{repositoryId}": (init) => {
        const i = repos.findIndex((r) => r.id === (init as Params).params.path.repositoryId);
        if (i >= 0) repos.splice(i, 1);
        return {};
      },
    },
    PATCH: {
      ...rules.PATCH,
      "/api/workspaces/{workspaceId}/projects/{projectId}": (init) => ({
        data: { ...project, ...((init as Params).body as object) },
      }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/milestones/{milestoneId}": (init) => ({
        data: { id: (init as Params).params.path.milestoneId, ...((init as Params).body as object) },
      }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/properties/{propertyId}": (init) => ({
        data: { ...sampleProjectOnlyProperty, ...((init as Params).body as object) },
      }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/work-repositories/{repositoryId}": (init) => {
        const { params, body } = init as Params;
        const repo = repos.find((r) => r.id === params.path.repositoryId)!;
        Object.assign(repo, body);
        return { data: repo };
      },
      "/api/workspaces/{workspaceId}/tasks/{taskId}": (init) => {
        const { params, body } = init as { params: { path: { taskId: string } }; body: object };
        const task = sampleTasks.find((t) => t.id === params.path.taskId) ?? sampleTasks[0];
        return { data: { ...task, ...body } };
      },
    },
    POST: {
      ...rules.POST,
      // ログイン中は sampleMembers[0](ワークスペースの admin。members の role を変えると、その人のロールが変わる)
      "/api/session": () => ({
        data: {
          id: sampleMembers[0].principal.id,
          displayName: sampleMembers[0].displayName,
          emailVerified: true,
          systemAdmin: false,
        },
      }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/work-repositories": (init) => {
        const body = (init as Params).body as { fullName: string; description: string; sandboxImage?: string };
        const created = { id: `repo-${repos.length + 1}`, sandboxImage: "", ...body };
        repos.push(created);
        return { data: created };
      },
      "/api/workspaces/{workspaceId}/projects/{projectId}/archive": () => ({ data: { ...project, archived: true } }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/unarchive": () => ({ data: { ...project, archived: false } }),
      "/api/workspaces/{workspaceId}/projects": (init) => ({
        data: { ...project, ...((init as Params).body as object), id: "new-project", myRole: "owner" },
      }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/milestones": (init) => ({
        data: { id: "new-milestone", description: "", status: "not_started", ...((init as Params).body as object) },
      }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/properties": (init) => ({
        data: { ...sampleProjectOnlyProperty, id: "new-property", ...((init as Params).body as object) },
      }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/issue-imports": (init) => {
        const { body } = init as { body: { issueNumber: number } };
        const issue = (opts.issues ?? sampleGithubIssues).find((i) => i.number === body.issueNumber);
        return {
          data: {
            ...sampleTasks[0],
            id: "imported",
            key: "WEB-7",
            title: issue?.title ?? "",
            issue: { repositoryFullName: "your-org/web", number: body.issueNumber, url: issue?.url ?? "" },
          },
        };
      },
      "/api/workspaces/{workspaceId}/projects/{projectId}/tasks": (init) => {
        const { body } = init as { body: { title: string } };
        return { data: { ...sampleTasks[0], id: "new", key: "WEB-6", title: body.title } };
      },
    },
  };
}
