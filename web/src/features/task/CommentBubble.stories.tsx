import type { Meta, StoryObj } from "@storybook/react-vite";
import { sampleComments, sampleMembers, sampleProject, sampleTasks, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { taskRoutes } from "../../testing/taskRoutes";
import { CommentBubble } from "./CommentBubble";

const [mention, reply, deleted, plain] = sampleComments;

const meta: Meta<typeof CommentBubble> = {
  title: "features/CommentBubble",
  component: CommentBubble,
  args: {
    workspaceId: sampleWorkspace.id,
    projectId: sampleProject.id,
    taskId: sampleTasks[1].id,
    comment: plain,
    members: sampleMembers,
    mine: false,
    canComment: true,
    onReply: () => {},
  },
  decorators: [withApi(taskRoutes().routes), (Story) => <div className="max-w-2xl bg-surface p-6">{Story()}</div>],
};
export default meta;

type Story = StoryObj<typeof CommentBubble>;

export const 通常: Story = {};

export const メンション: Story = { args: { comment: mention } };

// 自分のコメントは編集・削除のメニューを出す。編集したものは「編集済み」
export const 自分のコメント: Story = { args: { comment: reply, mine: true } };

export const 削除済み: Story = { args: { comment: deleted } };

export const 閲覧のみ: Story = { args: { canComment: false } };
