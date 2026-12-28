import type { Meta, StoryObj } from "@storybook/react-vite";
import { sampleTasks, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { taskRoutes } from "../../testing/taskRoutes";
import { LinkPullRequestDialog } from "./LinkPullRequestDialog";

const meta: Meta<typeof LinkPullRequestDialog> = {
  title: "features/LinkPullRequestDialog",
  component: LinkPullRequestDialog,
  args: { workspaceId: sampleWorkspace.id, task: sampleTasks[1], onClose: () => {} },
  decorators: [withApi(taskRoutes().routes)],
};
export default meta;

export const 通常: StoryObj<typeof LinkPullRequestDialog> = {};
