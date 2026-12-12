import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute, pendingRoute } from "../../testing/fakeApi";
import { projectRoutes } from "../../testing/projectRoutes";
import { sampleProject, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { ProjectLayout } from "./ProjectLayout";

const meta: Meta<typeof ProjectLayout> = {
  title: "features/ProjectLayout",
  component: ProjectLayout,
  args: {
    workspaceId: sampleWorkspace.id,
    projectId: sampleProject.id,
    tab: "overview",
    onSelectTab: () => {},
    children: <p className="m-0 text-ink-sub">タブの中身</p>,
  },
};
export default meta;

type Story = StoryObj<typeof ProjectLayout>;

export const 通常: Story = { decorators: [withApi(projectRoutes())] };

export const 見られない: Story = { args: { projectId: "00000000-0000-4000-8000-00000000ffff" }, decorators: [withApi(projectRoutes())] };

// オーナーでなければ設定のタブを出さない
export const 参加者: Story = { decorators: [withApi(projectRoutes({ myRole: "participant" }))] };

// 帯を出す。解除できるのはオーナーだけ
export const アーカイブ済み: Story = { decorators: [withApi(projectRoutes({ project: { archived: true } }))] };

export const アーカイブ済みの参加者: Story = {
  decorators: [withApi(projectRoutes({ myRole: "participant", project: { archived: true } }))],
};

export const 読み込み中: Story = {
  decorators: [withApi({ GET: { "/api/workspaces/{workspaceId}/projects/{projectId}": pendingRoute } })],
};

export const 読み込み失敗: Story = {
  decorators: [withApi({ GET: { "/api/workspaces/{workspaceId}/projects/{projectId}": failingRoute } })],
};
