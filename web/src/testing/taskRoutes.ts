import { ApiError } from "../api/client";
import type { components } from "../api/schema.gen";
import type { FakeRoutes } from "./fakeApi";
import type { githubRoutes } from "./githubRoutes";
import { projectRoutes } from "./projectRoutes";
import {
  sampleActivities,
  sampleAttachments,
  sampleComments,
  sampleMembers,
  sampleProject,
  sampleTasks,
  sampleTeams,
  summarize,
} from "./samples";

type Schemas = components["schemas"];

type Params = { params: { path: Record<string, string> }; body?: unknown };

// 古い順の all の最新 100 件(query.cursor があればそれより古い分)。カーソルは返した一番古い行の ID
function latestPage(all: { id: string }[], init: unknown) {
  const { query } = (init as { params: { query?: { cursor?: string } } }).params;
  const end = query?.cursor === undefined ? all.length : all.findIndex((x) => x.id === query.cursor);
  const start = Math.max(end - 100, 0);
  const headers: Record<string, string> = start > 0 ? { "X-Next-Cursor": all[start].id } : {};
  return { data: all.slice(start, end), response: new Response(null, { headers }) };
}

// タスク詳細の Story とテスト用の偽の API。プロジェクトの画面の偽の API(projectRoutes)に、
// キー・ID でのタスクの取得、アクティビティ・コメント・関連・購読、検索、変更の受け口を足す。
// tasks・comments を書き換えると取り直しの結果が変わる(テストで「他の人が変えた」を作る)。
// ログイン中は sampleMembers[0](佐藤 花子)
export function taskRoutes(
  opts: {
    myRole?: Schemas["ProjectRole"];
    tasks?: Schemas["Task"][];
    activities?: Schemas["Activity"][];
    relations?: Schemas["TaskRelation"][];
    comments?: Schemas["Comment"][];
    attachments?: Schemas["Attachment"][];
    subscribed?: boolean;
    pullRequests?: Schemas["PullRequest"][];
    agentRuns?: Schemas["AgentRun"][];
    github?: Parameters<typeof githubRoutes>[0];
    serviceAccounts?: Schemas["ServiceAccount"][];
  } = {},
) {
  const [me] = sampleMembers;
  const state = {
    tasks: [...(opts.tasks ?? sampleTasks)],
    comments: [...(opts.comments ?? sampleComments)],
    relations: [...(opts.relations ?? [])],
    attachments: [...(opts.attachments ?? sampleAttachments)],
    subscribed: opts.subscribed ?? true,
    pullRequests: [...(opts.pullRequests ?? [])],
  };
  const find = (id: string) => {
    const task = [...state.tasks, otherTask].find((t) => t.id === id);
    if (task === undefined) throw new ApiError(404, "not_found", "task not found");
    return task;
  };
  const base = projectRoutes({ myRole: opts.myRole, tasks: state.tasks, github: opts.github, serviceAccounts: opts.serviceAccounts });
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
      "/api/workspaces/{workspaceId}/projects/{projectId}/tasks": () => ({ data: summarize(state.tasks) }),
      "/api/workspaces/{workspaceId}/tasks/by-key/{key}": (init) => {
        const key = (init as Params).params.path.key;
        const task = state.tasks.find((t) => t.key === key);
        if (task === undefined) throw new ApiError(404, "not_found", "task not found");
        return { data: task };
      },
      "/api/workspaces/{workspaceId}/tasks/{taskId}": (init) => ({ data: find((init as Params).params.path.taskId) }),
      // 本物と同じく最新の 100 件を古い順に返し、残りがあれば X-Next-Cursor を付ける
      "/api/workspaces/{workspaceId}/tasks/{taskId}/activities": (init) =>
        latestPage(opts.activities ?? sampleActivities, init),
      "/api/workspaces/{workspaceId}/tasks/{taskId}/agent-runs": () => ({ data: opts.agentRuns ?? [] }),
      "/api/workspaces/{workspaceId}/tasks/{taskId}/relations": () => ({ data: [...state.relations] }),
      // 本物と同じく最新の 100 件を作成順に返し、残りがあれば X-Next-Cursor を付ける
      "/api/workspaces/{workspaceId}/tasks/{taskId}/comments": (init) => {
        const { taskId } = (init as Params).params.path;
        return latestPage(
          state.comments.filter((c) => c.taskId === taskId),
          init,
        );
      },
      "/api/workspaces/{workspaceId}/projects/{projectId}/mention-candidates": () => ({
        data: { members: sampleMembers.filter((m) => m.role !== "viewer"), teams: sampleTeams },
      }),
      "/api/workspaces/{workspaceId}/tasks/{taskId}/subscription": () => ({ data: { subscribed: state.subscribed } }),
      "/api/workspaces/{workspaceId}/tasks/{taskId}/pull-requests": () => ({ data: [...state.pullRequests] }),
      "/api/workspaces/{workspaceId}/tasks/{taskId}/attachments": (init) => ({
        data: state.attachments.filter((a) => a.taskId === (init as Params).params.path.taskId),
      }),
      "/api/workspaces/{workspaceId}/attachments/{attachmentId}/download-url": (init) => {
        const id = (init as Params).params.path.attachmentId;
        if (!state.attachments.some((a) => a.id === id)) throw new ApiError(404, "not_found", "attachment not found");
        return { data: { url: `https://files.example.test/${id}`, expiresAt: new Date(Date.now() + 300_000).toISOString() } };
      },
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
      "/api/workspaces/{workspaceId}/comments/{commentId}": (init) => {
        const { params, body } = init as Params;
        const input = body as Schemas["CommentUpdateInput"];
        state.comments = state.comments.map((c) =>
          c.id === params.path.commentId ? { ...c, body: input.body, editedAt: new Date().toISOString() } : c,
        );
        return { data: state.comments.find((c) => c.id === params.path.commentId) };
      },
    },
    POST: {
      ...base.POST,
      "/api/session": () => ({
        data: { id: me.principal.id, displayName: me.displayName, emailVerified: true, systemAdmin: false },
      }),
      "/api/workspaces/{workspaceId}/tasks/{taskId}/comments": (init) => {
        const { params, body } = init as Params;
        const input = body as Schemas["CommentCreateInput"];
        const comment: Schemas["Comment"] = {
          id: `comment-${state.comments.length + 1}`,
          taskId: params.path.taskId,
          parentId: input.parentId,
          author: me.principal,
          body: input.body,
          deleted: false,
          createdAt: new Date().toISOString(),
          mentions: [],
        };
        state.comments.push(comment);
        return { data: comment };
      },
      // 本物は multipart。bodySerializer が作る FormData の file を添付にする
      "/api/workspaces/{workspaceId}/tasks/{taskId}/attachments": (init) => {
        const { params, body, bodySerializer } = init as Params & { bodySerializer: (b: unknown) => FormData };
        const file = bodySerializer(body).get("file") as File;
        const attachment: Schemas["Attachment"] = {
          id: `00000000-0000-4000-8000-0000000e${String(state.attachments.length + 1).padStart(4, "0")}`,
          taskId: params.path.taskId,
          fileName: file.name,
          contentType: file.type === "" ? "application/octet-stream" : file.type,
          size: file.size,
          uploader: me.principal,
          createdAt: new Date().toISOString(),
        };
        state.attachments.push(attachment);
        return { data: attachment };
      },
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
      // GitHub の PR の URL なら紐づける(すでにあれば同じ PR を返す)。それ以外は 400
      "/api/workspaces/{workspaceId}/tasks/{taskId}/pull-requests": (init) => {
        const { url } = (init as Params).body as Schemas["PullRequestLinkInput"];
        const m = /^https:\/\/github\.com\/([^/]+\/[^/]+)\/pull\/(\d+)$/.exec(url);
        if (m === null) throw new ApiError(400, "validation", "not a pull request url");
        const found = state.pullRequests.find((p) => p.url === url);
        if (found !== undefined) return { data: found };
        const pr: Schemas["PullRequest"] = {
          id: `pull-request-${state.pullRequests.length + 1}`,
          repository: m[1],
          number: Number(m[2]),
          title: "紐づけた PR",
          url,
          state: "open",
          kind: "closes",
          review: "none",
          ci: "pending",
          updatedAt: new Date().toISOString(),
        };
        state.pullRequests.push(pr);
        return { data: pr };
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
      "/api/workspaces/{workspaceId}/tasks/{taskId}/pull-requests/{pullRequestId}": (init) => {
        const id = (init as Params).params.path.pullRequestId;
        state.pullRequests = state.pullRequests.filter((p) => p.id !== id);
        return {};
      },
      "/api/workspaces/{workspaceId}/attachments/{attachmentId}": (init) => {
        const id = (init as Params).params.path.attachmentId;
        state.attachments = state.attachments.filter((a) => a.id !== id);
        return {};
      },
      "/api/workspaces/{workspaceId}/comments/{commentId}": (init) => {
        const id = (init as Params).params.path.commentId;
        state.comments = state.comments.map((c) => (c.id === id ? { ...c, body: "", deleted: true, mentions: [] } : c));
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
