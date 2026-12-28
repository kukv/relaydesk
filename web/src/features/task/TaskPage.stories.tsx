import type { Meta, StoryObj } from "@storybook/react-vite";
import { ApiError } from "../../api/client";
import { failingRoute, pendingRoute } from "../../testing/fakeApi";
import { samplePullRequests } from "../../testing/githubRoutes";
import { sampleTasks, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { taskRoutes } from "../../testing/taskRoutes";
import { TaskPage } from "./TaskPage";

const [task1, task2, task3, task4, task5] = sampleTasks;

// 本文に見出し・チェックリスト・表・メンション・添付を入れたタスク
const richTask = {
  ...task2,
  body: [
    "一覧の画面を作る。<@user:00000000-0000-4000-8000-0000000000a1> に確認をお願いする。",
    "",
    "## やること",
    "",
    "- [x] 表の列を決める",
    "- [ ] グループ分け",
    "",
    "| 列 | 幅 |",
    "| --- | --- |",
    "| ID | 52px |",
    "| タイトル | 残り |",
    "",
    "[列の案.pdf](attachment:00000000-0000-4000-8000-000000000701)",
  ].join("\n"),
};
const tasks = sampleTasks.map((t) => (t.id === task2.id ? richTask : t));
const relations = [
  { id: "r1", kind: "blocks" as const, direction: "outgoing" as const, taskId: task4.id },
  { id: "r2", kind: "related" as const, direction: "outgoing" as const, taskId: task1.id },
];

const meta: Meta<typeof TaskPage> = {
  title: "features/TaskPage",
  component: TaskPage,
  args: { workspaceId: sampleWorkspace.id, taskKey: task2.key, onNavigate: () => {}, onKeyChange: () => {} },
  decorators: [(Story) => <div className="min-h-svh bg-ground">{Story()}</div>],
};
export default meta;

type Story = StoryObj<typeof TaskPage>;

export const 通常: Story = {
  decorators: [withApi(taskRoutes({ tasks, relations, pullRequests: samplePullRequests }).routes)],
};

// GitHub の Issue から取り込んだタスク(取り込み元のリンクと注意の一文を出す)
export const Issueから取り込み: Story = {
  decorators: [
    withApi(
      taskRoutes({
        tasks: sampleTasks.map((t) =>
          t.id === task2.id
            ? { ...t, issue: { repositoryFullName: "your-org/web", number: 12, url: "https://github.com/your-org/web/issues/12" } }
            : t,
        ),
      }).routes,
    ),
  ],
};

// 本文・子タスク・関連・プルリクエストが無いタスク(関連とプルリクエストは欄ごと出さない)
export const 空: Story = { args: { taskKey: task5.key }, decorators: [withApi(taskRoutes().routes)] };

// 子タスクの詳細(子タスクの欄を出さず、タイトルの下とパンくずに親を出す)
export const 子タスク: Story = { args: { taskKey: task3.key }, decorators: [withApi(taskRoutes().routes)] };

// 権限が足りないときは編集の入力を読み取りの表示にする
export const 閲覧のみ: Story = {
  decorators: [
    withApi(taskRoutes({ tasks, relations, pullRequests: samplePullRequests, myRole: "viewer", subscribed: false }).routes),
  ],
};

const loading = taskRoutes().routes;
export const 読み込み中: Story = {
  decorators: [
    withApi({ ...loading, GET: { ...loading.GET, "/api/workspaces/{workspaceId}/tasks/by-key/{key}": pendingRoute } }),
  ],
};

const failing = taskRoutes().routes;
export const 読み込み失敗: Story = {
  decorators: [
    withApi({ ...failing, GET: { ...failing.GET, "/api/workspaces/{workspaceId}/tasks/by-key/{key}": failingRoute } }),
  ],
};

const gone = taskRoutes().routes;
export const 見られなくなった: Story = {
  decorators: [
    withApi({
      ...gone,
      GET: {
        ...gone.GET,
        "/api/workspaces/{workspaceId}/tasks/by-key/{key}": () => {
          throw new ApiError(404, "not_found", "not found");
        },
      },
    }),
  ],
};

// 受信箱の右のプレビュー(1 列。子タスク・関連・その他の操作を出さず「タスクを開く」を出す)
export const 受信箱のプレビュー: Story = {
  args: { compact: true },
  decorators: [
    withApi(taskRoutes({ tasks, relations }).routes),
    (Story) => <div className="w-160 border-l border-line">{Story()}</div>,
  ],
};
