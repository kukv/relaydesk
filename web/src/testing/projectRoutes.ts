import { ApiError } from "../api/client";
import type { components } from "../api/schema.gen";
import type { FakeRoutes } from "./fakeApi";
import { githubRoutes } from "./githubRoutes";
import { ruleRoutes } from "./ruleRoutes";
import {
  sampleLabels,
  sampleMembers,
  sampleMilestones,
  sampleProject,
  sampleProperties,
  sampleStatuses,
  sampleTasks,
  sampleTeams,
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

export const sampleContext = "## 進め方\n\n- 小さい作業は 1 日で終わる大きさに分ける";

// プロジェクトの画面(枠と各タブ)の Story 用の偽の API。プロパティは優先度と見積もりを選んだ状態。
// PATCH・POST・PUT は受けた内容をそのまま返す(取り直しで元の値に戻る)。DELETE は何も返さない(204)
export function projectRoutes(
  opts: {
    myRole?: Schemas["ProjectRole"];
    tasks?: Schemas["Task"][];
    project?: Partial<Schemas["Project"]>;
    context?: string;
    github?: Parameters<typeof githubRoutes>[0];
  } = {},
): FakeRoutes {
  const [priority, estimate, archived] = sampleProperties;
  const project: Schemas["Project"] = {
    ...sampleProject,
    ...opts.project,
    myRole: opts.myRole ?? opts.project?.myRole ?? sampleProject.myRole,
  };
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
  // 設定タブのリポジトリの節
  const github = githubRoutes({ canEdit: project.myRole === "owner", ...opts.github }).routes;
  return {
    GET: {
      ...rules.GET,
      ...github.GET,
      "/api/workspaces/{workspaceId}/projects": () => ({ data: [project] }),
      "/api/workspaces/{workspaceId}/projects/{projectId}": (init) => ({ data: found(init) }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/context": (init) => {
        found(init);
        return { data: { context: opts.context ?? sampleContext } };
      },
      "/api/workspaces/{workspaceId}/projects/{projectId}/tasks": () => ({ data: opts.tasks ?? sampleTasks }),
      "/api/workspaces/{workspaceId}/statuses": () => ({ data: sampleStatuses }),
      "/api/workspaces/{workspaceId}/members": () => ({ data: sampleMembers }),
      "/api/workspaces/{workspaceId}/teams": () => ({ data: sampleTeams }),
      "/api/workspaces/{workspaceId}/labels": () => ({ data: sampleLabels }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/milestones": () => ({ data: sampleMilestones }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/properties": () => ({ data: projectProperties() }),
    },
    PUT: {
      ...rules.PUT,
      ...github.PUT,
      "/api/workspaces/{workspaceId}/projects/{projectId}/context": (init) => ({ data: (init as Params).body }),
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
    },
    DELETE: {
      ...rules.DELETE,
      "/api/workspaces/{workspaceId}/projects/{projectId}/participants/{kind}/{participantId}": () => ({}),
      "/api/workspaces/{workspaceId}/projects/{projectId}/milestones/{milestoneId}": () => ({}),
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
      "/api/workspaces/{workspaceId}/tasks/{taskId}": (init) => {
        const { params, body } = init as { params: { path: { taskId: string } }; body: object };
        const task = sampleTasks.find((t) => t.id === params.path.taskId) ?? sampleTasks[0];
        return { data: { ...task, ...body } };
      },
    },
    POST: {
      ...rules.POST,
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
      "/api/workspaces/{workspaceId}/projects/{projectId}/tasks": (init) => {
        const { body } = init as { body: { title: string } };
        return { data: { ...sampleTasks[0], id: "new", key: "WEB-6", title: body.title } };
      },
    },
  };
}
