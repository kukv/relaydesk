import type { Meta, StoryObj } from "@storybook/react-vite";
import { sampleApp, sampleInstallations, sampleReviewerApp, githubRoutes } from "../../testing/githubRoutes";
import { sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { ReviewerAppSection } from "./ReviewerAppSection";

// 読み込み中・読み込み失敗は、連携を読む GithubSection の Story にある
const base = {
  enabled: true,
  canManage: true,
  app: sampleApp,
  installations: sampleInstallations,
  reviewApps: [],
  reviewerInstallations: [],
};
const created = { ...base, reviewerApp: sampleReviewerApp, reviewerInstallations: sampleInstallations };

const meta: Meta<typeof ReviewerAppSection> = {
  title: "features/ReviewerAppSection",
  component: ReviewerAppSection,
  // GitHub へ移らないよう、Manifest の送信は何もしない
  args: { workspaceId: sampleWorkspace.id, integration: created, submitManifest: () => {} },
  decorators: [withApi(githubRoutes().routes)],
};
export default meta;

type Story = StoryObj<typeof ReviewerAppSection>;

export const 通常: Story = {};
export const スマホ: Story = { globals: { viewport: { value: "mobile", isRotated: false } } };
export const 管理者でない: Story = { args: { integration: { ...created, canManage: false } } };
// 実装用だけが入っているアカウントがある
export const 一部だけインストール: Story = {
  args: { integration: { ...created, reviewerInstallations: sampleInstallations.slice(1) } },
};
export const インストールなし: Story = { args: { integration: { ...created, reviewerInstallations: [] } } };
export const 空: Story = { args: { integration: base } };
export const 空_スマホ: Story = { ...空, globals: スマホ.globals };
export const 空_管理者でない: Story = { args: { integration: { ...base, canManage: false } } };
