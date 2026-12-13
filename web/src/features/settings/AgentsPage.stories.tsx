import type { Meta, StoryObj } from "@storybook/react-vite";
import { agentRoutes } from "../../testing/agentRoutes";
import { sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { AgentsPage } from "./AgentsPage";

const meta: Meta<typeof AgentsPage> = {
  title: "features/AgentsPage",
  component: AgentsPage,
  args: { workspaceId: sampleWorkspace.id },
};
export default meta;

type Story = StoryObj<typeof AgentsPage>;

export const 通常: Story = { decorators: [withApi(agentRoutes().routes)] };
export const 管理者でない: Story = { decorators: [withApi(agentRoutes({ canManage: false }).routes)] };
export const 無効: Story = { decorators: [withApi(agentRoutes({ enabled: false }).routes)] };
export const スマホ: Story = {
  globals: { viewport: { value: "mobile", isRotated: false } },
  decorators: [withApi(agentRoutes().routes)],
};
