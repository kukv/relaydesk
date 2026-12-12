import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute } from "../../testing/fakeApi";
import { sampleMembers, sampleTeams, sampleWorkspace } from "../../testing/samples";
import { settingsRoutes } from "../../testing/settingsRoutes";
import { withApi } from "../../testing/StoryProviders";
import { TeamsPage } from "./TeamsPage";

const meta: Meta<typeof TeamsPage> = {
  title: "features/TeamsPage",
  component: TeamsPage,
  args: { workspaceId: sampleWorkspace.id },
};
export default meta;

type Story = StoryObj<typeof TeamsPage>;

const [, ichiro] = sampleMembers;
const [frontend] = sampleTeams;

export const 管理者: Story = { decorators: [withApi(settingsRoutes().routes)] };

// チームの管理者(ワークスペースの admin でない)は自分のチームのメンバーだけ出し入れできる
export const チームの管理者: Story = {
  decorators: [
    withApi(
      settingsRoutes({
        me: ichiro,
        teams: [
          { ...frontend, members: [{ userId: ichiro.principal.id, displayName: ichiro.displayName, role: "admin" }] },
          { id: "team-ops", name: "運用", members: [] },
        ],
      }).routes,
    ),
  ],
};

export const 見るだけ: Story = { decorators: [withApi(settingsRoutes({ me: ichiro }).routes)] };

export const 空: Story = { decorators: [withApi(settingsRoutes({ teams: [] }).routes)] };

export const 読み込み失敗: Story = {
  decorators: [
    withApi({
      ...settingsRoutes().routes,
      GET: { ...settingsRoutes().routes.GET, "/api/workspaces/{workspaceId}/teams": failingRoute },
    }),
  ],
};
