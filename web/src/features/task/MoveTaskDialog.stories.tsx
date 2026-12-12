import type { Meta, StoryObj } from "@storybook/react-vite";
import { sampleTasks, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { taskRoutes } from "../../testing/taskRoutes";
import { MoveTaskDialog } from "./MoveTaskDialog";

const meta: Meta<typeof MoveTaskDialog> = {
  title: "features/MoveTaskDialog",
  component: MoveTaskDialog,
  args: { workspaceId: sampleWorkspace.id, task: sampleTasks[1], open: true, onOpenChange: () => {} },
  decorators: [withApi(taskRoutes().routes)],
};
export default meta;

export const 通常: StoryObj<typeof MoveTaskDialog> = {};
