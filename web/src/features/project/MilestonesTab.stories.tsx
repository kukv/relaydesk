import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute, pendingRoute } from "../../testing/fakeApi";
import { projectRoutes } from "../../testing/projectRoutes";
import { sampleProject, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { MilestonesTab } from "./MilestonesTab";

const meta: Meta<typeof MilestonesTab> = {
  title: "features/MilestonesTab",
  component: MilestonesTab,
  args: { workspaceId: sampleWorkspace.id, projectId: sampleProject.id },
};
export default meta;

type Story = StoryObj<typeof MilestonesTab>;

const milestones = "/api/workspaces/{workspaceId}/projects/{projectId}/milestones";

export const 通常: Story = { decorators: [withApi(projectRoutes())] };

export const 閲覧のみ: Story = { decorators: [withApi(projectRoutes({ myRole: "viewer" }))] };

export const 空: Story = {
  decorators: [withApi({ ...projectRoutes(), GET: { ...projectRoutes().GET, [milestones]: () => ({ data: [] }) } })],
};

export const 読み込み中: Story = {
  decorators: [withApi({ ...projectRoutes(), GET: { ...projectRoutes().GET, [milestones]: pendingRoute } })],
};

export const 読み込み失敗: Story = {
  decorators: [withApi({ ...projectRoutes(), GET: { ...projectRoutes().GET, [milestones]: failingRoute } })],
};
