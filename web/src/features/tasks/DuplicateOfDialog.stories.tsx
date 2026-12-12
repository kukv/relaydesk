import type { Meta, StoryObj } from "@storybook/react-vite";
import { pendingRoute } from "../../testing/fakeApi";
import { projectRoutes } from "../../testing/projectRoutes";
import { sampleTasks, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { DuplicateOfDialog } from "./DuplicateOfDialog";

const meta: Meta<typeof DuplicateOfDialog> = {
  title: "features/DuplicateOfDialog",
  component: DuplicateOfDialog,
  args: {
    workspaceId: sampleWorkspace.id,
    task: sampleTasks[2],
    open: true,
    onOpenChange: () => {},
    onSelect: () => {},
  },
};
export default meta;

type Story = StoryObj<typeof DuplicateOfDialog>;

export const 通常: Story = { decorators: [withApi(projectRoutes())] };

export const 読み込み中: Story = {
  decorators: [withApi({ GET: { "/api/workspaces/{workspaceId}/projects/{projectId}/tasks": pendingRoute } })],
};
