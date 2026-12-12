import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute } from "../../testing/fakeApi";
import { projectRoutes } from "../../testing/projectRoutes";
import { sampleProject, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { WorkflowTab } from "./WorkflowTab";

const meta: Meta<typeof WorkflowTab> = {
  title: "features/WorkflowTab",
  component: WorkflowTab,
  args: { workspaceId: sampleWorkspace.id, projectId: sampleProject.id, onNavigate: () => {} },
};
export default meta;

type Story = StoryObj<typeof WorkflowTab>;

const rules = "/api/workspaces/{workspaceId}/projects/{projectId}/rules";

// オーナー: 切り替え・並べ替え・追加・メニューを出す
export const 通常: Story = { decorators: [withApi(projectRoutes())] };

// 参加者: 読むだけ(実行の記録は見られる)
export const 参加者: Story = { decorators: [withApi(projectRoutes({ myRole: "participant" }))] };

export const 空: Story = {
  decorators: [withApi({ ...projectRoutes(), GET: { ...projectRoutes().GET, [rules]: () => ({ data: [] }) } })],
};

export const 読み込み失敗: Story = {
  decorators: [withApi({ ...projectRoutes(), GET: { ...projectRoutes().GET, [rules]: failingRoute } })],
};
