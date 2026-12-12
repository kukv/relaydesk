import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute, pendingRoute, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { githubRoutes } from "../../testing/githubRoutes";
import { sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { GithubSection } from "./GithubSection";

const meta: Meta<typeof GithubSection> = {
  title: "features/GithubSection",
  component: GithubSection,
  args: { workspaceId: sampleWorkspace.id },
};
export default meta;

type Story = StoryObj<typeof GithubSection>;

function withIntegration(route: FakeRoute): FakeRoutes {
  const { routes } = githubRoutes();
  return { ...routes, GET: { ...routes.GET, "/api/workspaces/{workspaceId}/github": route } };
}

export const 通常: Story = { decorators: [withApi(githubRoutes().routes)] };
export const 管理者でない: Story = { decorators: [withApi(githubRoutes({ canManage: false }).routes)] };
export const 空: Story = { decorators: [withApi(githubRoutes({ installations: [] }).routes)] };
export const 無効: Story = { decorators: [withApi(githubRoutes({ enabled: false }).routes)] };
export const 読み込み中: Story = { decorators: [withApi(withIntegration(pendingRoute))] };
export const 読み込み失敗: Story = { decorators: [withApi(withIntegration(failingRoute))] };
