import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute } from "../../testing/fakeApi";
import { sampleWorkspace } from "../../testing/samples";
import { settingsRoutes } from "../../testing/settingsRoutes";
import { withApi } from "../../testing/StoryProviders";
import { ServiceAccountsSection } from "./ServiceAccountsSection";

const meta: Meta<typeof ServiceAccountsSection> = {
  title: "features/ServiceAccountsSection",
  component: ServiceAccountsSection,
  args: { workspaceId: sampleWorkspace.id, canEdit: true },
};
export default meta;

type Story = StoryObj<typeof ServiceAccountsSection>;

const { routes } = settingsRoutes();

export const 通常: Story = { decorators: [withApi(settingsRoutes().routes)] };
export const 管理者でない: Story = { args: { canEdit: false }, decorators: [withApi(settingsRoutes().routes)] };
export const 空: Story = { decorators: [withApi(settingsRoutes({ serviceAccounts: [] }).routes)] };
export const 読み込み失敗: Story = {
  decorators: [
    withApi({ ...routes, GET: { ...routes.GET, "/api/workspaces/{workspaceId}/service-accounts": failingRoute } }),
  ],
};
export const スマホ: Story = {
  globals: { viewport: { value: "mobile", isRotated: false } },
  decorators: [withApi(settingsRoutes().routes)],
};
