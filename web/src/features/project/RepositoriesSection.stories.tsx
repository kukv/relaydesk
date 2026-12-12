import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute } from "../../testing/fakeApi";
import { githubRoutes, sampleRepositories } from "../../testing/githubRoutes";
import { sampleProject, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { RepositoriesSection } from "./RepositoriesSection";

const meta: Meta<typeof RepositoriesSection> = {
  title: "features/RepositoriesSection",
  component: RepositoriesSection,
  args: { workspaceId: sampleWorkspace.id, projectId: sampleProject.id },
};
export default meta;

type Story = StoryObj<typeof RepositoriesSection>;

const [api, , web] = sampleRepositories;
const two = [
  { repository: web, isDefault: true },
  { repository: api, isDefault: false },
];

export const 通常: Story = { decorators: [withApi(githubRoutes({ projectRepositories: two }).routes)] };
export const 変えられない人: Story = {
  decorators: [withApi(githubRoutes({ projectRepositories: two, canEdit: false }).routes)],
};
export const 空: Story = { decorators: [withApi(githubRoutes({ projectRepositories: [] }).routes)] };
export const ワークスペースにリポジトリなし: Story = {
  decorators: [withApi(githubRoutes({ repositories: [], projectRepositories: [] }).routes)],
};
export const 読み込み失敗: Story = {
  decorators: [
    withApi({
      ...githubRoutes().routes,
      GET: {
        ...githubRoutes().routes.GET,
        "/api/workspaces/{workspaceId}/projects/{projectId}/repositories": failingRoute,
      },
    }),
  ],
};
