import type { components } from "../api/schema.gen";

type Schemas = components["schemas"];

// テストと Story で使うサンプルデータ。ID は互いに参照が合うようにそろえる。

export const sampleWorkspace: Schemas["Workspace"] = {
  id: "00000000-0000-4000-8000-000000000001",
  name: "開発チーム",
  description: "プロダクト開発のタスクを管理する",
};

// 先頭がログイン中の利用者(admin)。member と viewer を 1 人ずつ。
export const sampleMembers: Schemas["Member"][] = [
  {
    principal: { kind: "user", id: "00000000-0000-4000-8000-0000000000a1" },
    displayName: "佐藤 花子",
    role: "admin",
    serviceAccount: false,
    automation: false,
  },
  {
    principal: { kind: "user", id: "00000000-0000-4000-8000-0000000000a2" },
    displayName: "鈴木 一郎",
    role: "member",
    serviceAccount: false,
    automation: false,
  },
  {
    principal: { kind: "user", id: "00000000-0000-4000-8000-0000000000a3" },
    displayName: "田中 美咲",
    role: "viewer",
    serviceAccount: false,
    automation: false,
  },
];

// 自動化の run の依頼者のサービスアカウント。役割の変更・外す・担当者や参加者の候補には出ない。
export const sampleServiceAccount: Schemas["Member"] = {
  principal: { kind: "user", id: "00000000-0000-4000-8000-0000000000af" },
  displayName: "自動化",
  role: "member",
  serviceAccount: true,
  automation: true,
};

// 管理者が作ったサービスアカウント(今いるもの・削除済み)。メンバーの一覧に出るのは今いるものだけ。
export const sampleServiceAccounts: Schemas["ServiceAccount"][] = [
  {
    id: "00000000-0000-4000-8000-0000000000b1",
    name: "脆弱性検知",
    description: "脆弱性を見つけたらタスクを作る",
    deleted: false,
  },
  {
    id: "00000000-0000-4000-8000-0000000000b2",
    name: "旧バックアップ監視",
    description: "",
    deleted: true,
  },
];

export const sampleNamedServiceAccount: Schemas["Member"] = {
  principal: { kind: "user", id: sampleServiceAccounts[0].id },
  displayName: sampleServiceAccounts[0].name,
  role: "member",
  serviceAccount: true,
  automation: false,
};

const [hanako, ichiro] = sampleMembers.map((m) => m.principal);

// サーバの既定のステータス(domain/status の Defaults)と同じ 8 つ。色はサーバが小文字にそろえて返す。
export const sampleStatuses: Schemas["Status"][] = [
  {
    id: "00000000-0000-4000-8000-000000000b01",
    name: "Backlog",
    color: "#94a3b8",
    category: "backlog",
    duplicate: false,
    position: 0,
  },
  {
    id: "00000000-0000-4000-8000-000000000b02",
    name: "ToDo",
    color: "#64748b",
    category: "not_started",
    duplicate: false,
    position: 1,
  },
  {
    id: "00000000-0000-4000-8000-000000000b03",
    name: "In Progress",
    color: "#ca8a04",
    category: "in_progress",
    duplicate: false,
    position: 2,
  },
  {
    id: "00000000-0000-4000-8000-000000000b08",
    name: "On Hold",
    color: "#9333ea",
    category: "on_hold",
    duplicate: false,
    position: 3,
  },
  {
    id: "00000000-0000-4000-8000-000000000b04",
    name: "In Review",
    color: "#16a34a",
    category: "in_review",
    duplicate: false,
    position: 4,
  },
  {
    id: "00000000-0000-4000-8000-000000000b05",
    name: "Done",
    color: "#2563eb",
    category: "done",
    duplicate: false,
    position: 5,
  },
  {
    id: "00000000-0000-4000-8000-000000000b06",
    name: "Cancel",
    color: "#9ca3af",
    category: "canceled",
    duplicate: false,
    position: 6,
  },
  {
    id: "00000000-0000-4000-8000-000000000b07",
    name: "Duplicate",
    color: "#9ca3af",
    category: "canceled",
    duplicate: true,
    position: 7,
  },
];

const [, todo, doing, , review, done] = sampleStatuses;

export const sampleProject: Schemas["Project"] = {
  id: "00000000-0000-4000-8000-000000000c01",
  key: "WEB",
  name: "Web 画面の刷新",
  description: "タスク管理の画面を作り直す",
  archived: false,
  startDate: "2026-12-01",
  endDate: "2027-01-31",
  status: "in_progress",
  visibility: "public",
  ownerId: hanako.id,
  participants: [
    { kind: "user", id: hanako.id },
    { kind: "user", id: ichiro.id },
  ],
  myRole: "owner",
};

// 単一選択「優先度」(末尾はアーカイブ済みの選択肢)・数値「見積もり」・アーカイブ済みの定義 1 つ。
export const sampleProperties: Schemas["Property"][] = [
  {
    id: "00000000-0000-4000-8000-000000000d01",
    name: "優先度",
    type: "single_select",
    options: [
      { id: "00000000-0000-4000-8000-000000000e01", name: "高", color: "#dc2626", archived: false },
      { id: "00000000-0000-4000-8000-000000000e02", name: "中", color: "#ca8a04", archived: false },
      { id: "00000000-0000-4000-8000-000000000e03", name: "低", color: "#64748b", archived: false },
      { id: "00000000-0000-4000-8000-000000000e04", name: "保留", color: "#9333ea", archived: true },
    ],
    position: 0,
    archived: false,
    projectOnly: false,
  },
  {
    id: "00000000-0000-4000-8000-000000000d02",
    name: "見積もり",
    type: "number",
    options: [],
    position: 1,
    archived: false,
    projectOnly: false,
  },
  {
    id: "00000000-0000-4000-8000-000000000d03",
    name: "旧カテゴリ",
    type: "text",
    options: [],
    position: 2,
    archived: true,
    projectOnly: false,
  },
];

const [priority, estimate] = sampleProperties;
const [high, middle, low] = priority.options;

export const sampleLabels: Schemas["Label"][] = [
  { id: "00000000-0000-4000-8000-000000000f01", name: "バグ", color: "#dc2626" },
  { id: "00000000-0000-4000-8000-000000000f02", name: "UI", color: "#2563eb" },
];

const [bug, ui] = sampleLabels;

export const sampleTeams: Schemas["Team"][] = [
  {
    id: "00000000-0000-4000-8000-000000000601",
    name: "フロントエンド",
    members: [
      { userId: hanako.id, displayName: "佐藤 花子", role: "admin" },
      { userId: ichiro.id, displayName: "鈴木 一郎", role: "member" },
    ],
  },
];

// プロジェクト WEB のマイルストーン。
export const sampleMilestones: Schemas["Milestone"][] = [
  {
    id: "00000000-0000-4000-8000-000000000501",
    name: "α 版",
    description: "主要な画面が一通り動く",
    startDate: "2026-12-01",
    dueDate: "2026-12-20",
    status: "in_progress",
  },
  {
    id: "00000000-0000-4000-8000-000000000502",
    name: "β 版",
    description: "",
    dueDate: "2027-01-31",
    status: "not_started",
  },
];

const [alpha] = sampleMilestones;

function task(
  n: number,
  fields: Omit<
    Schemas["Task"],
    | "id"
    | "key"
    | "projectId"
    | "body"
    | "createdBy"
    | "createdAt"
    | "labelIds"
    | "assignees"
    | "properties"
    | "pullRequests"
  > &
    Partial<Pick<Schemas["Task"], "body" | "labelIds" | "assignees" | "properties" | "pullRequests">>,
): Schemas["Task"] {
  return {
    id: `00000000-0000-4000-8000-0000000001${String(n).padStart(2, "0")}`,
    key: `${sampleProject.key}-${n}`,
    projectId: sampleProject.id,
    body: "",
    labelIds: [],
    assignees: [],
    properties: [],
    pullRequests: { open: 0, draft: 0, merged: 0, closed: 0 },
    createdBy: hanako,
    createdAt: "2026-12-01T09:00:00Z",
    ...fields,
  };
}

// 一覧の応答の形(本物と同じく本文を落とす)。
export function summarize(tasks: Schemas["Task"][]): Schemas["TaskSummary"][] {
  return tasks.map((task) => {
    const summary: Schemas["TaskSummary"] & { body?: string } = { ...task };
    delete summary.body;
    return summary;
  });
}

export const sampleTasks: Schemas["Task"][] = [
  task(1, {
    title: "ログイン画面を作る",
    body: "OIDC でサインインできるようにする。\n\n- ウェルカム画面\n- コールバック",
    statusId: done.id,
    startDate: "2026-12-01",
    dueDate: "2026-12-05",
    assignees: [{ kind: "user", id: hanako.id }],
    properties: [
      { propertyId: priority.id, value: high.id },
      { propertyId: estimate.id, value: 3 },
    ],
    updatedAt: "2026-12-05T08:30:00Z",
  }),
  task(2, {
    title: "タスクの一覧を作る",
    statusId: doing.id,
    startDate: "2026-12-08",
    dueDate: "2026-12-20",
    assignees: [{ kind: "user", id: ichiro.id }],
    labelIds: [ui.id],
    milestoneId: alpha.id,
    properties: [
      { propertyId: priority.id, value: high.id },
      { propertyId: estimate.id, value: 5 },
    ],
    updatedAt: "2026-12-11T10:00:00Z",
  }),
  task(3, {
    title: "一覧の絞り込みを足す",
    statusId: todo.id,
    dueDate: "2026-12-24",
    assignees: [{ kind: "user", id: ichiro.id }],
    parentId: "00000000-0000-4000-8000-000000000102",
    properties: [{ propertyId: priority.id, value: middle.id }],
    updatedAt: "2026-12-10T15:00:00Z",
  }),
  task(4, {
    title: "受信箱の画面を作る",
    statusId: review.id,
    startDate: "2026-12-09",
    dueDate: "2026-12-12",
    assignees: [{ kind: "user", id: hanako.id }],
    properties: [{ propertyId: priority.id, value: middle.id }],
    updatedAt: "2026-12-12T01:00:00Z",
  }),
  task(5, {
    title: "ダークテーマの色を見直す",
    statusId: todo.id,
    labelIds: [bug.id, ui.id],
    properties: [{ propertyId: priority.id, value: low.id }],
    updatedAt: "2026-12-02T09:00:00Z",
  }),
];

const [, listTask, , inboxTask] = sampleTasks;

// タスク WEB-2 のコメント。返信 1 つと削除済み 1 つを含む。
export const sampleComments: Schemas["Comment"][] = [
  {
    id: "00000000-0000-4000-8000-000000000201",
    taskId: listTask.id,
    author: ichiro,
    body: `<@user:${hanako.id}> 列の並びはデザインの見本に合わせてよいですか?`,
    deleted: false,
    createdAt: "2026-12-10T09:00:00Z",
    mentions: [{ kind: "user", id: hanako.id }],
  },
  {
    id: "00000000-0000-4000-8000-000000000202",
    taskId: listTask.id,
    parentId: "00000000-0000-4000-8000-000000000201",
    author: hanako,
    body: "はい、見本の通りでお願いします。",
    deleted: false,
    editedAt: "2026-12-10T10:05:00Z",
    createdAt: "2026-12-10T10:00:00Z",
    mentions: [],
  },
  {
    id: "00000000-0000-4000-8000-000000000203",
    taskId: listTask.id,
    author: ichiro,
    body: "",
    deleted: true,
    createdAt: "2026-12-10T11:00:00Z",
    mentions: [],
  },
  {
    id: "00000000-0000-4000-8000-000000000204",
    taskId: listTask.id,
    author: ichiro,
    body: "一覧の **グループ分け** まで実装しました。確認をお願いします。",
    deleted: false,
    createdAt: "2026-12-11T10:00:00Z",
    mentions: [],
  },
];

// タスク WEB-2 の添付(アップロードの古い順)。画像 1 つと PDF 1 つ。
export const sampleAttachments: Schemas["Attachment"][] = [
  {
    id: "00000000-0000-4000-8000-000000000d01",
    taskId: listTask.id,
    fileName: "一覧の画面案.png",
    contentType: "image/png",
    size: 245760,
    uploader: hanako,
    createdAt: "2026-12-09T09:00:00Z",
  },
  {
    id: "00000000-0000-4000-8000-000000000d02",
    taskId: listTask.id,
    fileName: "一覧の仕様.pdf",
    contentType: "application/pdf",
    size: 1258291,
    uploader: ichiro,
    createdAt: "2026-12-09T10:00:00Z",
  },
];

// Story で添付の画像として描く絵(外から読まないよう data URL で持つ)
export const samplePictureUrl = `data:image/svg+xml,${encodeURIComponent(
  '<svg xmlns="http://www.w3.org/2000/svg" width="480" height="270"><rect width="480" height="270" fill="#EEF0FF"/><rect x="24" y="24" width="432" height="32" rx="6" fill="#C7D2FE"/><rect x="24" y="72" width="432" height="20" rx="4" fill="#E0E7FF"/><rect x="24" y="100" width="432" height="20" rx="4" fill="#E0E7FF"/><rect x="24" y="128" width="300" height="20" rx="4" fill="#E0E7FF"/></svg>',
)}`;

// タスク WEB-2 のアクティビティ(古い順)。
export const sampleActivities: Schemas["Activity"][] = [
  {
    id: "00000000-0000-4000-8000-000000000301",
    kind: "created",
    actor: { kind: "user", principal: hanako },
    changes: [],
    at: "2026-12-01T09:00:00Z",
  },
  {
    id: "00000000-0000-4000-8000-000000000302",
    kind: "updated",
    actor: { kind: "user", principal: hanako },
    changes: [{ field: "assignees", from: [], to: [{ kind: "user", id: ichiro.id }] }],
    at: "2026-12-08T09:00:00Z",
  },
  {
    id: "00000000-0000-4000-8000-000000000303",
    kind: "updated",
    actor: { kind: "user", principal: ichiro },
    changes: [{ field: "status", from: todo.id, to: doing.id }],
    at: "2026-12-11T10:00:00Z",
  },
];

// ログイン中の利用者(佐藤 花子)の受信箱。未読 3 つ(うち 1 つはスヌーズ中)と既読 1 つ。
export const sampleNotifications: Schemas["Notification"][] = [
  {
    id: "00000000-0000-4000-8000-000000000401",
    kind: "mentioned",
    taskId: listTask.id,
    taskKey: listTask.key,
    taskTitle: listTask.title,
    commentId: sampleComments[0].id,
    actor: { kind: "user", principal: ichiro },
    read: false,
    createdAt: "2026-12-10T09:00:00Z",
  },
  {
    id: "00000000-0000-4000-8000-000000000402",
    kind: "commented",
    taskId: listTask.id,
    taskKey: listTask.key,
    taskTitle: listTask.title,
    commentId: sampleComments[3].id,
    actor: { kind: "user", principal: ichiro },
    read: false,
    createdAt: "2026-12-11T10:00:00Z",
  },
  {
    id: "00000000-0000-4000-8000-000000000403",
    kind: "assigned",
    taskId: inboxTask.id,
    taskKey: inboxTask.key,
    taskTitle: inboxTask.title,
    actor: { kind: "user", principal: ichiro },
    read: true,
    createdAt: "2026-12-09T09:00:00Z",
  },
  {
    id: "00000000-0000-4000-8000-000000000404",
    kind: "status_changed",
    taskId: inboxTask.id,
    taskKey: inboxTask.key,
    taskTitle: inboxTask.title,
    actor: { kind: "user", principal: ichiro },
    read: false,
    snoozedUntil: "2026-12-13T00:00:00Z",
    createdAt: "2026-12-12T01:00:00Z",
  },
];

// 自動化ルール。ワークスペースの層は既定のルール 3 と、ラベルが消えて壊れたルール(無効)。
// プロジェクト WEB の層は 1 つ(優先度が高なら子タスクにラベル「UI」を付ける)
export const sampleWorkspaceRules: Schemas["Rule"][] = [
  {
    id: "00000000-0000-4000-8000-000000001101",
    name: "親タスクがキャンセルされたら子タスクもキャンセルにする",
    enabled: true,
    position: 0,
    trigger: { kind: "status_changed", to: { category: "canceled" } },
    conditions: [],
    actions: [{ kind: "set_status", target: "children", status: { category: "canceled" } }],
    problems: [],
    canEdit: true,
  },
  {
    id: "00000000-0000-4000-8000-000000001102",
    name: "バグにはラベルを付ける",
    enabled: false,
    position: 1,
    trigger: { kind: "task_created" },
    conditions: [],
    actions: [{ kind: "add_label", target: "self", labelId: "00000000-0000-4000-8000-000000000fff" }],
    problems: ["missing_label"],
    canEdit: true,
  },
];

export const sampleProjectRules: Schemas["Rule"][] = [
  {
    id: "00000000-0000-4000-8000-000000001111",
    projectId: sampleProject.id,
    name: "優先度が高なら子タスクに UI を付ける",
    enabled: true,
    position: 0,
    trigger: { kind: "task_updated", fields: [`property:${priority.id}`] },
    conditions: [{ kind: "property", op: "eq", propertyId: priority.id, value: high.id }],
    actions: [{ kind: "add_label", target: "children", labelId: ui.id }],
    problems: [],
    canEdit: true,
  },
];

// 既定のルール 3 の実行の記録(新しい順)
export const sampleRuleRuns: Schemas["RuleRun"][] = [
  {
    id: "00000000-0000-4000-8000-000000001203",
    ruleId: sampleWorkspaceRules[0].id,
    taskId: sampleTasks[1].id,
    taskKey: sampleTasks[1].key,
    outcome: "failed",
    detail: "時間をおいても処理できませんでした",
    at: "2026-12-12T09:00:00Z",
  },
  {
    id: "00000000-0000-4000-8000-000000001202",
    ruleId: sampleWorkspaceRules[0].id,
    taskId: sampleTasks[1].id,
    taskKey: sampleTasks[1].key,
    outcome: "no_change",
    detail: "",
    at: "2026-12-11T09:00:00Z",
  },
  {
    id: "00000000-0000-4000-8000-000000001201",
    ruleId: sampleWorkspaceRules[0].id,
    taskId: sampleTasks[0].id,
    taskKey: sampleTasks[0].key,
    outcome: "applied",
    detail: "",
    at: "2026-12-10T09:00:00Z",
  },
];

// ワークスペースのエージェント
export const sampleAgents: Schemas["Agent"][] = [
  {
    id: "00000000-0000-4000-8000-0000000000e1",
    name: "coder",
    displayName: "実装担当",
    model: "claude-opus-5-5",
    effort: "high",
    instructions: "指示されたタスクをコードに落とし、PR を出す",
    createdAt: "2026-12-10T09:00:00Z",
  },
  {
    id: "00000000-0000-4000-8000-0000000000e2",
    name: "reviewer",
    displayName: "レビュー担当",
    model: "claude-sonnet-5-5",
    effort: "medium",
    instructions: "",
    createdAt: "2026-12-11T09:00:00Z",
  },
];

// プロジェクトに登録した作業するリポジトリ(例の値)
export const sampleWorkRepositories: Schemas["WorkRepository"][] = [
  {
    id: "00000000-0000-4000-8000-0000000000f1",
    fullName: "your-org/web",
    description: "画面のコード",
    sandboxImage: "",
  },
  {
    id: "00000000-0000-4000-8000-0000000000f2",
    fullName: "your-org/api",
    description: "サーバのコード",
    sandboxImage: "example.com/sandbox/go:1.25",
  },
];

// 作業するリポジトリの開いている Issue(取り込みの候補。例の値)。2 件目は取り込み済みで、取り込んだタスクは sampleTasks の 1 件目
export const sampleGithubIssues: Schemas["GitHubIssue"][] = [
  {
    number: 12,
    title: "ログイン後にワークスペースの一覧が空になる",
    author: "octocat",
    url: "https://github.com/your-org/web/issues/12",
    createdAt: "2026-12-10T09:00:00Z",
    imported: false,
  },
  {
    number: 9,
    title: "ダークテーマで文字が読めない",
    author: "hubot",
    url: "https://github.com/your-org/web/issues/9",
    createdAt: "2026-12-05T09:00:00Z",
    imported: true,
    importedTaskId: "00000000-0000-4000-8000-000000000101",
    importedTaskKey: "WEB-1",
  },
  {
    number: 7,
    title: "古い Issue(取り込んだタスクは見られない)",
    author: "octocat",
    url: "https://github.com/your-org/web/issues/7",
    createdAt: "2026-12-01T09:00:00Z",
    imported: true,
  },
];

// GitHub App が入っているリポジトリ(登録の候補。例の値)
export const sampleGithubRepositories: Schemas["GithubRepository"][] = [
  { id: 1001, fullName: "your-org/web", private: true },
  { id: 1002, fullName: "your-org/api", private: true },
  { id: 1003, fullName: "your-org/docs", private: false },
];

// タスクのエージェントの run(sampleMembers[0] の依頼)。running・completed・failed・canceled の 4 つ
const agentRunBase: Schemas["AgentRun"] = {
  id: "00000000-0000-4000-8000-000000000a01",
  agentId: sampleAgents[0].id,
  agent: { name: sampleAgents[0].name, displayName: sampleAgents[0].displayName },
  requesterId: sampleMembers[0].principal.id,
  model: "claude-opus-5-5",
  effort: "high",
  mode: "edit",
  origin: "mention",
  state: "completed",
  endReason: "completed",
  createdAt: "2026-12-11T09:00:00Z",
  startedAt: "2026-12-11T09:00:05Z",
  endedAt: "2026-12-11T09:03:00Z",
  usage: { input: 60000, cacheWrite: 10000, cacheRead: 20000, output: 30000, weighted: 120000 },
  tokenLimit: 1000000,
  questions: [],
  steps: [
    { at: "2026-12-11T09:00:20Z", tool: "read_file", summary: "web/src/App.tsx を読んだ", isError: false },
    { at: "2026-12-11T09:01:10Z", tool: "edit_file", summary: "web/src/App.tsx を書き換えた", isError: false },
  ],
};
export const sampleAgentRuns: Schemas["AgentRun"][] = [
  agentRunBase,
  {
    ...agentRunBase,
    id: "00000000-0000-4000-8000-000000000a02",
    state: "running",
    endReason: undefined,
    endedAt: undefined,
    createdAt: "2026-12-12T09:00:00Z",
    usage: { input: 20000, cacheWrite: 0, cacheRead: 0, output: 5000, weighted: 25000 },
    steps: [{ at: "2026-12-12T09:00:20Z", tool: "run_tests", summary: "テストが 2 件失敗した", isError: true }],
  },
  {
    ...agentRunBase,
    id: "00000000-0000-4000-8000-000000000a03",
    state: "failed",
    endReason: "token_limit",
    createdAt: "2026-12-12T10:00:00Z",
    usage: { input: 900000, cacheWrite: 0, cacheRead: 0, output: 100000, weighted: 1000000 },
  },
  {
    ...agentRunBase,
    id: "00000000-0000-4000-8000-000000000a04",
    state: "canceled",
    endReason: "canceled_by_user",
    createdAt: "2026-12-12T11:00:00Z",
    steps: [],
  },
];
