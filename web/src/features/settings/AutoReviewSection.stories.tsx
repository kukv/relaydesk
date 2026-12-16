import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute } from "../../testing/fakeApi";
import { agentRoutes } from "../../testing/agentRoutes";
import { sampleAgents, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { AutoReviewSection } from "./AutoReviewSection";

// 読み込み中は何も出さない。設定の読み込み失敗はエラーと再試行、一覧の読み込み失敗はレビュー役の名前だけが読めない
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
export const エージェントが無い: Story = {
  decorators: [withApi(agentRoutes({ agents: [] }).routes)],
};
export const 設定の読み込み失敗: Story = {
  decorators: [
    withApi({
      ...agentRoutes().routes,
      GET: {
        ...agentRoutes().routes.GET,
        "/api/workspaces/{workspaceId}/agent-review-settings": failingRoute,
      },
    }),
  ],
};
export const 一覧の読み込み失敗: Story = {
  decorators: [
    withApi({
      ...agentRoutes({ reviewerAgentId: sampleAgents[1].id }).routes,
      GET: {
        ...agentRoutes({ reviewerAgentId: sampleAgents[1].id }).routes.GET,
        "/api/workspaces/{workspaceId}/agents": failingRoute,
      },
    }),
  ],
};
