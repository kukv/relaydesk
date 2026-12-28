import type { Meta, StoryObj } from "@storybook/react-vite";
import { sampleTasks, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { taskRoutes } from "../../testing/taskRoutes";
import { AddRelationDialog } from "./AddRelationDialog";
import { relationChoices } from "./useRelationMutations";

const meta: Meta<typeof AddRelationDialog> = {
  title: "features/AddRelationDialog",
  component: AddRelationDialog,
  args: {
    workspaceId: sampleWorkspace.id,
    taskId: sampleTasks[1].id,
    choice: relationChoices[0],
    onClose: () => {},
  },
  decorators: [withApi(taskRoutes().routes)],
};
export default meta;

export const 通常: StoryObj<typeof AddRelationDialog> = {};
