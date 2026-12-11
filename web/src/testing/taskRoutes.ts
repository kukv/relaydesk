import { ApiError } from "../api/client";
import type { components } from "../api/schema.gen";
import type { FakeRoutes } from "./fakeApi";
import { projectRoutes } from "./projectRoutes";
import { sampleActivities, sampleProject, sampleTasks } from "./samples";

type Schemas = components["schemas"];

type Params = { params: { path: Record<string, string> }; body?: unknown };

// タスク詳細の Story とテスト用の偽の API。プロジェクトの画面の偽の API(projectRoutes)に、
// キー・ID でのタスクの取得、アクティビティ・関連・購読、検索、変更の受け口を足す。
// tasks を書き換えると取り直しの結果が変わる(テストで「他の人が変えた」を作る)
export function taskRoutes(
  opts: {
    myRole?: Schemas["ProjectRole"];
    tasks?: Schemas["Task"][];
    activities?: Schemas["Activity"][];
    relations?: Schemas["TaskRelation"][];
    subscribed?: boolean;
  } = {},
) {
  const state = {
    tasks: [...(opts.tasks ?? sampleTasks)],
    relations: [...(opts.relations ?? [])],
    subscribed: opts.subscribed ?? true,
  };
  const find = (id: string) => {
    const task = [...state.tasks, otherTask].find((t) => t.id === id);
    if (task === undefined) throw new ApiError(404, "not_found", "task not found");
    return task;
  };
  const base = projectRoutes({ myRole: opts.myRole, tasks: state.tasks });
  const otherProject: Schemas["Project"] = {
    ...sampleProject,
    id: "00000000-0000-4000-8000-000000000c03",
    key: "APP",
    name: "スマホアプリ",
    myRole: "participant",
  };
  // 別のプロジェクト(APP)のタスク。プロジェクトのタスクの一覧には出ず、ID と検索でだけ引ける
  const otherTask: Schemas["Task"] = {
    ...sampleTasks[0],
    id: "00000000-0000-4000-8000-000000000191",
    key: "APP-3",
    projectId: otherProject.id,
    title: "アプリのログイン画面",
    parentId: undefined,
  };
  const routes: FakeRoutes = {
    GET: {
      ...base.GET,
      "/api/workspaces/{workspaceId}/projects": () => ({
        data: [{ ...sampleProject, myRole: opts.myRole ?? sampleProject.myRole }, otherProject],
      }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/tasks": () => ({ data: [...state.tasks] }),
      "/api/workspaces/{workspaceId}/tasks/by-key/{key}": (init) => {
        const key = (init as Params).params.path.key;
        const task = state.tasks.find((t) => t.key === key);
        if (task === undefined) throw new ApiError(404, "not_found", "task not found");
        return { data: task };
      },
      "/api/workspaces/{workspaceId}/tasks/{taskId}": (init) => ({ data: find((init as Params).params.path.taskId) }),
      "/api/workspaces/{workspaceId}/tasks/{taskId}/activities": () => ({ data: opts.activities ?? sampleActivities }),
      "/api/workspaces/{workspaceId}/tasks/{taskId}/relations": () => ({ data: [...state.relations] }),
      "/api/workspaces/{workspaceId}/tasks/{taskId}/subscription": () => ({ data: { subscribed: state.subscribed } }),
      // タイトルの部分一致(サーバは見られるプロジェクトのタスクだけを返す)
      "/api/workspaces/{workspaceId}/search": (init) => {
        const q = (init as { params: { query: { q: string } } }).params.query.q.toLowerCase();
        const tasks = [...state.tasks, otherTask]
          .filter((t) => t.title.toLowerCase().includes(q))
          .map(({ id, projectId, key, title, updatedAt }) => ({ id, projectId, key, title, updatedAt }));
        return { data: { tasks, comments: [] } };
      },
    },
    PATCH: {
      "/api/workspaces/{workspaceId}/tasks/{taskId}": (init) => {
        const { params, body } = init as Params;
        const task = { ...find(params.path.taskId), ...(body as object) };
        state.tasks = state.tasks.map((t) => (t.id === task.id ? task : t));
        return { data: task };
      },
    },
    POST: {
      ...base.POST,
      "/api/workspaces/{workspaceId}/tasks/{taskId}/relations": (init) => {
        const { body } = init as Params;
        const input = body as Schemas["TaskRelationInput"];
        const relation: Schemas["TaskRelation"] = {
          id: `relation-${state.relations.length + 1}`,
          kind: input.kind,
          direction: "outgoing",
          taskId: input.targetTaskId,
        };
        state.relations.push(relation);
        return { data: relation };
      },
      "/api/workspaces/{workspaceId}/tasks/{taskId}/move": (init) => {
        const { params } = init as Params;
        const task = { ...find(params.path.taskId), projectId: otherProject.id, key: `${otherProject.key}-1` };
        state.tasks = state.tasks.map((t) => (t.id === task.id ? task : t));
        return { data: task };
      },
    },
    PUT: {
      "/api/workspaces/{workspaceId}/tasks/{taskId}/subscription": () => {
        state.subscribed = true;
        return { data: { subscribed: true } };
      },
    },
    DELETE: {
      "/api/workspaces/{workspaceId}/tasks/{taskId}": (init) => {
        const id = (init as Params).params.path.taskId;
        state.tasks = state.tasks.filter((t) => t.id !== id);
        return {};
      },
      "/api/workspaces/{workspaceId}/tasks/{taskId}/relations/{relationId}": (init) => {
        const id = (init as Params).params.path.relationId;
        state.relations = state.relations.filter((r) => r.id !== id);
        return {};
      },
      "/api/workspaces/{workspaceId}/tasks/{taskId}/subscription": () => {
        state.subscribed = false;
        return { data: { subscribed: false } };
      },
    },
  };
  return { routes, state, otherProject, otherTask };
}
