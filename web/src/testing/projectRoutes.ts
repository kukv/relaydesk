import type { components } from "../api/schema.gen";
import type { FakeRoutes } from "./fakeApi";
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

// プロジェクトの画面(枠とタスクのタブ)の Story 用の偽の API。プロパティは優先度と見積もりを選んだ状態。
// PATCH・POST は受けた内容をそのまま返す(取り直しで元の値に戻る)
export function projectRoutes(
  opts: { myRole?: Schemas["ProjectRole"]; tasks?: Schemas["Task"][] } = {},
): FakeRoutes {
  const [priority, estimate, archived] = sampleProperties;
  return {
    GET: {
      "/api/workspaces/{workspaceId}/projects": () => ({
        data: [{ ...sampleProject, myRole: opts.myRole ?? sampleProject.myRole }],
      }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/tasks": () => ({ data: opts.tasks ?? sampleTasks }),
      "/api/workspaces/{workspaceId}/statuses": () => ({ data: sampleStatuses }),
      "/api/workspaces/{workspaceId}/members": () => ({ data: sampleMembers }),
      "/api/workspaces/{workspaceId}/teams": () => ({ data: sampleTeams }),
      "/api/workspaces/{workspaceId}/labels": () => ({ data: sampleLabels }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/milestones": () => ({ data: sampleMilestones }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/properties": () => ({
        data: [
          { property: priority, selected: true },
          { property: estimate, selected: true },
          { property: archived, selected: false },
        ],
      }),
    },
    PATCH: {
      "/api/workspaces/{workspaceId}/tasks/{taskId}": (init) => {
        const { params, body } = init as { params: { path: { taskId: string } }; body: object };
        const task = sampleTasks.find((t) => t.id === params.path.taskId) ?? sampleTasks[0];
        return { data: { ...task, ...body } };
      },
    },
    POST: {
      "/api/workspaces/{workspaceId}/projects/{projectId}/tasks": (init) => {
        const { body } = init as { body: { title: string } };
        return { data: { ...sampleTasks[0], id: "new", key: "WEB-6", title: body.title } };
      },
    },
  };
}
