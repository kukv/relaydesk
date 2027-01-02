import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { sampleServiceAccount, sampleWorkspace } from "../../testing/samples";
import { settingsRoutes } from "../../testing/settingsRoutes";
import { withApi } from "../../testing/StoryProviders";
import { SettingsLayout } from "./SettingsLayout";

const meta: Meta<typeof SettingsLayout> = {
  title: "features/SettingsLayout",
  component: SettingsLayout,
  args: { workspaceId: sampleWorkspace.id, onNavigate: () => {} },
};
export default meta;

type Story = StoryObj<typeof SettingsLayout>;

const admin = () => settingsRoutes().routes;
const member = () => settingsRoutes({ role: "member" }).routes;

// GET の 1 つを差し替える
function withGet(routes: FakeRoutes, path: string, route: FakeRoute): FakeRoutes {
  return { ...routes, GET: { ...routes.GET, [path]: route } };
}

export const 一般: Story = { args: { section: "general" }, decorators: [withApi(admin())] };
export const 一般_管理者でない: Story = { args: { section: "general" }, decorators: [withApi(member())] };

export const メンバー: Story = { args: { section: "members" }, decorators: [withApi(admin())] };
// サービスアカウントは「サービスアカウント」の印で出し、ロールの変更と外す操作を出さない
export const メンバー_サービスアカウントあり: Story = {
  args: { section: "members" },
  decorators: [withApi(settingsRoutes({ serviceAccount: sampleServiceAccount }).routes)],
};
export const メンバー_管理者でない: Story = { args: { section: "members" }, decorators: [withApi(member())] };
export const メンバー_招待なし: Story = {
  args: { section: "members" },
  decorators: [withApi(settingsRoutes({ invitations: [] }).routes)],
};
export const メンバー_読み込み失敗: Story = {
  args: { section: "members" },
  decorators: [withApi(withGet(admin(), "/api/workspaces/{workspaceId}/invitations", failingRoute))],
};

export const チーム: Story = { args: { section: "teams" }, decorators: [withApi(admin())] };
export const エージェント: Story = { args: { section: "agents" }, decorators: [withApi(admin())] };
export const サービスアカウント: Story = { args: { section: "service-accounts" }, decorators: [withApi(admin())] };
export const 使用量: Story = { args: { section: "usage" }, decorators: [withApi(admin())] };

export const ステータス: Story = { args: { section: "statuses" }, decorators: [withApi(admin())] };
export const ステータス_管理者でない: Story = { args: { section: "statuses" }, decorators: [withApi(member())] };
export const ステータス_読み込み失敗: Story = {
  args: { section: "statuses" },
  decorators: [withApi(withGet(admin(), "/api/workspaces/{workspaceId}/statuses", failingRoute))],
};

export const ラベル: Story = { args: { section: "labels" }, decorators: [withApi(admin())] };
export const ラベル_空: Story = {
  args: { section: "labels" },
  decorators: [withApi(withGet(admin(), "/api/workspaces/{workspaceId}/labels", () => ({ data: [] })))],
};

export const カスタムプロパティ: Story = { args: { section: "properties" }, decorators: [withApi(admin())] };
export const カスタムプロパティ_空: Story = {
  args: { section: "properties" },
  decorators: [withApi(settingsRoutes({ properties: [] }).routes)],
};
export const カスタムプロパティ_読み込み失敗: Story = {
  args: { section: "properties" },
  decorators: [withApi(withGet(admin(), "/api/workspaces/{workspaceId}/properties", failingRoute))],
};

export const ルール: Story = { args: { section: "rules" }, decorators: [withApi(admin())] };
export const ルール_管理者でない: Story = { args: { section: "rules" }, decorators: [withApi(member())] };
export const ルール_空: Story = {
  args: { section: "rules" },
  decorators: [withApi(withGet(admin(), "/api/workspaces/{workspaceId}/rules", () => ({ data: [] })))],
};
export const ルール_読み込み失敗: Story = {
  args: { section: "rules" },
  decorators: [withApi(withGet(admin(), "/api/workspaces/{workspaceId}/rules", failingRoute))],
};

export const GitHub連携: Story = { args: { section: "github" }, decorators: [withApi(admin())] };
export const GitHub連携_管理者でない: Story = { args: { section: "github" }, decorators: [withApi(member())] };
// 無効ならメニューに出さない(URL で開いたときの文)
export const GitHub連携_無効: Story = {
  args: { section: "github" },
  decorators: [withApi(settingsRoutes({ github: { enabled: false } }).routes)],
};
