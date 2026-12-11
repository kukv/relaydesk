import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute } from "../../testing/fakeApi";
import { projectRoutes } from "../../testing/projectRoutes";
import { sampleProject, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { ContextTab } from "./ContextTab";

const meta: Meta<typeof ContextTab> = {
  title: "features/ContextTab",
  component: ContextTab,
  args: { workspaceId: sampleWorkspace.id, projectId: sampleProject.id },
};
export default meta;

type Story = StoryObj<typeof ContextTab>;

export const オーナー: Story = { decorators: [withApi(projectRoutes())] };

export const 参加者: Story = { decorators: [withApi(projectRoutes({ myRole: "participant" }))] };

export const 空: Story = { decorators: [withApi(projectRoutes({ context: "" }))] };

export const 読み込み失敗: Story = {
  decorators: [
    withApi({
      ...projectRoutes(),
      GET: { ...projectRoutes().GET, "/api/workspaces/{workspaceId}/projects/{projectId}/context": failingRoute },
    }),
  ],
};
