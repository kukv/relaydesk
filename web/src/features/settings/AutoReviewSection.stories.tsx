import type { Meta, StoryObj } from "@storybook/react-vite";
import { agentRoutes } from "../../testing/agentRoutes";
import { sampleAgents, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { AutoReviewSection } from "./AutoReviewSection";

// 読み込み中・読み込み失敗は、エージェントの一覧を読む AgentsPage の Story にある(この節は読めるまで何も出さない)
const meta: Meta<typeof AutoReviewSection> = {
  title: "features/AutoReviewSection",
  component: AutoReviewSection,
  args: { workspaceId: sampleWorkspace.id },
  decorators: [withApi(agentRoutes().routes)],
};
export default meta;

type Story = StoryObj<typeof AutoReviewSection>;

export const 通常: Story = {};
export const レビュー役あり: Story = {
  decorators: [withApi(agentRoutes({ reviewerAgentId: sampleAgents[1].id }).routes)],
};
export const レビュー用のAppが無い: Story = {
  decorators: [withApi(agentRoutes({ reviewerAppRegistered: false }).routes)],
};
export const 管理者でない: Story = {
  decorators: [withApi(agentRoutes({ canManage: false, reviewerAgentId: sampleAgents[1].id }).routes)],
};
export const スマホ: Story = {
  globals: { viewport: { value: "mobile", isRotated: false } },
  decorators: [withApi(agentRoutes({ reviewerAppRegistered: false }).routes)],
};
