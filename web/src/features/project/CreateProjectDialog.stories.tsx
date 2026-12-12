import type { Meta, StoryObj } from "@storybook/react-vite";
import { ApiError } from "../../api/client";
import { projectRoutes } from "../../testing/projectRoutes";
import { sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { CreateProjectDialog } from "./CreateProjectDialog";

const meta: Meta<typeof CreateProjectDialog> = {
  title: "features/CreateProjectDialog",
  component: CreateProjectDialog,
  args: { workspaceId: sampleWorkspace.id, open: true, onOpenChange: () => {}, onCreated: () => {} },
  decorators: [withApi(projectRoutes())],
};
export default meta;

type Story = StoryObj<typeof CreateProjectDialog>;

export const 通常: Story = {};

// 作るとサーバが 400 を返す(キーの形が違う)。キーと名前を入れて「作る」を押すと文言が出る
export const キーの形が違う: Story = {
  decorators: [
    withApi({
      ...projectRoutes(),
      POST: {
        "/api/workspaces/{workspaceId}/projects": () => {
          throw new ApiError(400, "validation", "validation: project key must match ^[A-Z][A-Z0-9]{1,9}$");
        },
      },
    }),
  ],
};
