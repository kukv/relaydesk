import type { Meta, StoryObj } from "@storybook/react-vite";
import { sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { CreateWorkspaceDialog } from "./CreateWorkspaceDialog";

const meta: Meta<typeof CreateWorkspaceDialog> = {
  title: "features/CreateWorkspaceDialog",
  component: CreateWorkspaceDialog,
  args: { open: true, onOpenChange: () => {}, onCreated: () => {} },
  decorators: [
    withApi({
      POST: { "/api/workspaces": () => ({ data: sampleWorkspace }) },
      GET: { "/api/workspaces": () => ({ data: [sampleWorkspace] }) },
    }),
  ],
};
export default meta;

export const Default: StoryObj<typeof CreateWorkspaceDialog> = {};
