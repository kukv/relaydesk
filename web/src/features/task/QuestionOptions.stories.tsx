import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { sampleComments, sampleTasks, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { QuestionOptions } from "./QuestionOptions";

const meta: Meta<typeof QuestionOptions> = {
  title: "features/QuestionOptions",
  component: QuestionOptions,
  args: {
    workspaceId: sampleWorkspace.id,
    taskId: sampleTasks[1].id,
    canComment: true,
    question: { commentId: sampleComments[0].id, options: ["今のまま進める", "別の案にする", "いったん止める"], waiting: true },
  },
  decorators: [
    withApi({ POST: { "/api/workspaces/{workspaceId}/tasks/{taskId}/comments": fn(() => ({ data: sampleComments[0] })) } }),
    (Story) => <div className="max-w-2xl bg-surface p-6">{Story()}</div>,
  ],
};
export default meta;

type Story = StoryObj<typeof QuestionOptions>;

export const 待っている: Story = {};

// 答えたあとも選択肢は残るが押せない
export const 答えた: Story = {
  args: { question: { commentId: sampleComments[0].id, options: ["今のまま進める", "別の案にする"], waiting: false } },
};

export const 選択肢なし: Story = {
  args: { question: { commentId: sampleComments[0].id, options: [], waiting: true } },
};

export const 閲覧のみ: Story = { args: { canComment: false } };
