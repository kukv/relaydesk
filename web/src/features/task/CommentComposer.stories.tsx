import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute } from "../../testing/fakeApi";
import { sampleProject, sampleTasks, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { taskRoutes } from "../../testing/taskRoutes";
import { CommentComposer } from "./CommentComposer";

const meta: Meta<typeof CommentComposer> = {
  title: "features/CommentComposer",
  component: CommentComposer,
  args: {
    workspaceId: sampleWorkspace.id,
    projectId: sampleProject.id,
    taskId: sampleTasks[1].id,
    label: "コメント",
    submitLabel: "送信",
    onSubmit: () => new Promise((resolve) => setTimeout(resolve, 800)),
  },
  decorators: [(Story) => <div className="flex max-w-2xl bg-surface p-6">{Story()}</div>],
};
export default meta;

type Story = StoryObj<typeof CommentComposer>;

const routes = taskRoutes().routes;

// @ を打つとメンションの候補が出る
export const 通常: Story = { decorators: [withApi(routes)] };

export const 編集: Story = {
  args: { label: "コメントを編集", submitLabel: "保存", initialBody: "一覧の **グループ分け** まで実装しました。", onCancel: () => {} },
  decorators: [withApi(routes)],
};

// 送信に失敗しても入力は残る(通知は送る側の mutation が出す)
export const 送信失敗: Story = {
  args: { onSubmit: () => Promise.reject(new Error("network")) },
  decorators: [withApi(routes)],
};

// 候補を取れなくても入力と送信はできる(@ で候補が出ないだけ)
export const 候補の読み込み失敗: Story = {
  decorators: [
    withApi({
      ...routes,
      GET: { ...routes.GET, "/api/workspaces/{workspaceId}/projects/{projectId}/mention-candidates": failingRoute },
    }),
  ],
};
