import type { components } from "../api/schema.gen";
import { addDays } from "../features/tasks/dates";
import type { FakeRoutes } from "./fakeApi";
import {
  sampleLabels,
  sampleMembers,
  sampleProject,
  sampleStatuses,
  sampleTasks,
  sampleTeams,
  summarize,
} from "./samples";

type Schemas = components["schemas"];

const [hanako] = sampleMembers.map((m) => m.principal);
const [frontend] = sampleTeams;
const [, todo, doing, , review, done] = sampleStatuses;
const [task1, task2, , task4, task5] = sampleTasks;

// 2 つ目のプロジェクト(マイタスクはプロジェクトをまたぐ)
export const sampleOpsProject: Schemas["Project"] = {
  ...sampleProject,
  id: "00000000-0000-4000-8000-000000000c02",
  key: "OPS",
  name: "サーバー基盤",
  myRole: "participant",
};

/**
 * ログイン中の利用者(佐藤 花子)のマイタスク。期限は today からの相対で、期限の 5 つのまとまりに 1 件ずつ入る
 * (today が日曜なら「今週」は空になり、翌日の期限は「それ以降」に入る)。
 * 自分の担当とチーム(フロントエンド)の担当が混ざり、完了した期限切れのタスクも 1 件含む。
 */
export function sampleMyTasks(today: string): Schemas["Task"][] {
  const ops = (n: number, fields: Partial<Schemas["Task"]>): Schemas["Task"] => ({
    ...task1,
    id: `00000000-0000-4000-8000-0000000002${String(n).padStart(2, "0")}`,
    key: `OPS-${n}`,
    projectId: sampleOpsProject.id,
    labelIds: [],
    properties: [],
    ...fields,
  });
  return [
    { ...task1, statusId: done.id, dueDate: addDays(today, -3), assignees: [{ kind: "user", id: hanako.id }] },
    { ...task2, statusId: doing.id, dueDate: addDays(today, -1), assignees: [{ kind: "user", id: hanako.id }] },
    { ...task4, statusId: review.id, dueDate: today, assignees: [{ kind: "team", id: frontend.id }] },
    { ...task5, statusId: todo.id, dueDate: undefined, assignees: [{ kind: "user", id: hanako.id }] },
    ops(1, {
      title: "バックアップの保存先を決める",
      statusId: todo.id,
      dueDate: addDays(today, 1),
      assignees: [{ kind: "user", id: hanako.id }],
    }),
    ops(2, {
      title: "証明書の自動更新を見直す",
      statusId: doing.id,
      dueDate: addDays(today, 30),
      assignees: [{ kind: "team", id: frontend.id }],
    }),
  ];
}

// マイタスクの画面の偽の API
export function myTasksRoutes(opts: { tasks: Schemas["Task"][] }): FakeRoutes {
  return {
    GET: {
      "/api/workspaces/{workspaceId}/my-tasks": () => ({ data: summarize(opts.tasks) }),
      "/api/workspaces/{workspaceId}/projects": () => ({ data: [sampleProject, sampleOpsProject] }),
      "/api/workspaces/{workspaceId}/statuses": () => ({ data: sampleStatuses }),
      "/api/workspaces/{workspaceId}/members": () => ({ data: sampleMembers }),
      "/api/workspaces/{workspaceId}/teams": () => ({ data: sampleTeams }),
      "/api/workspaces/{workspaceId}/labels": () => ({ data: sampleLabels }),
    },
  };
}
