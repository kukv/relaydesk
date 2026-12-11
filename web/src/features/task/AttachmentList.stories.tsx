import type { Meta, StoryObj } from "@storybook/react-vite";
import { sampleTasks, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { taskRoutes } from "../../testing/taskRoutes";
import { AttachmentList } from "./AttachmentList";

const meta: Meta<typeof AttachmentList> = {
  title: "features/AttachmentList",
  component: AttachmentList,
  args: { workspaceId: sampleWorkspace.id, taskId: sampleTasks[1].id, canEdit: true },
  decorators: [withApi(taskRoutes().routes), (Story) => <div className="max-w-2xl bg-surface p-6">{Story()}</div>],
};
export default meta;

type Story = StoryObj<typeof AttachmentList>;

// 名前で開き、ゴミ箱で確認してから消す
export const 通常: Story = {};

// viewer には削除を出さない
export const 閲覧のみ: Story = { args: { canEdit: false } };
