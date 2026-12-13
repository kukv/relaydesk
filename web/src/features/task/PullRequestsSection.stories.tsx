import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute, pendingRoute } from "../../testing/fakeApi";
import { samplePullRequests } from "../../testing/githubRoutes";
import { sampleTasks, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { taskRoutes } from "../../testing/taskRoutes";
import { PullRequestsSection } from "./PullRequestsSection";

const [, task2] = sampleTasks;
const list = "/api/workspaces/{workspaceId}/tasks/{taskId}/pull-requests";

const meta: Meta<typeof PullRequestsSection> = {
  title: "features/PullRequestsSection",
  component: PullRequestsSection,
  args: { workspaceId: sampleWorkspace.id, task: task2, canEdit: true },
  decorators: [(Story) => <div className="max-w-2xl bg-surface p-6">{Story()}</div>],
};
export default meta;

type Story = StoryObj<typeof PullRequestsSection>;

// 状態(オープン・ドラフト・マージ済み・クローズ)とレビュー・CI の印を並べる
export const 通常: Story = { decorators: [withApi(taskRoutes({ pullRequests: samplePullRequests }).routes)] };

// スマホ(840px 未満): リンク・メニューのボタンはタップ対象 44px。印とメニューは次の行に回る
export const スマホ: Story = {
  globals: { viewport: { value: "mobile", isRotated: false } },
  decorators: [withApi(taskRoutes({ pullRequests: samplePullRequests }).routes)],
};

// 参照の PR には「参照」の印が付く(閉じる PR には付かない)
export const 参照あり: Story = {
  decorators: [
    withApi(
      taskRoutes({
        pullRequests: [samplePullRequests[0], { ...samplePullRequests[1], kind: "refs" }],
      }).routes,
    ),
  ],
};

export const 空: Story = { decorators: [withApi(taskRoutes().routes)] };

export const 閲覧のみ: Story = {
  args: { canEdit: false },
  decorators: [withApi(taskRoutes({ pullRequests: samplePullRequests }).routes)],
};

const loading = taskRoutes().routes;
export const 読み込み中: Story = {
  decorators: [withApi({ ...loading, GET: { ...loading.GET, [list]: pendingRoute } })],
};

const failing = taskRoutes().routes;
export const 読み込み失敗: Story = {
  decorators: [withApi({ ...failing, GET: { ...failing.GET, [list]: failingRoute } })],
};

// GitHub 連携が無効なら節ごと出さない(何も描かない)
export const 連携が無効: Story = {
  decorators: [withApi(taskRoutes({ pullRequests: samplePullRequests, github: { enabled: false } }).routes)],
};

// ワークスペースに GitHub App が無い: 一覧は出すが「PR を紐づける」は出さない
export const Appなし: Story = {
  decorators: [withApi(taskRoutes({ pullRequests: samplePullRequests, github: { app: null } }).routes)],
};
