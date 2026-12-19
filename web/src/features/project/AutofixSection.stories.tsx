import type { Meta, StoryObj } from "@storybook/react-vite";
import { ApiError } from "../../api/client";
import { failingRoute } from "../../testing/fakeApi";
import { projectRoutes } from "../../testing/projectRoutes";
import { sampleAgents, sampleMembers, sampleProject, sampleWorkRepositories, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { AutofixSection } from "./AutofixSection";

const settingsPath = "/api/workspaces/{workspaceId}/projects/{projectId}/autofix-settings";
const base = { workRepositories: sampleWorkRepositories, agents: sampleAgents };
const enabled = {
  enabled: true,
  workRepositoryId: sampleWorkRepositories[0].id,
  agentId: sampleAgents[0].id,
  contactUserId: sampleMembers[1].principal.id,
  enabledAt: "2026-12-19T10:00:00Z",
};

const meta: Meta<typeof AutofixSection> = {
  title: "features/AutofixSection",
  component: AutofixSection,
  args: { workspaceId: sampleWorkspace.id, projectId: sampleProject.id },
};
export default meta;

type Story = StoryObj<typeof AutofixSection>;

// まだ保存していない(オフ)。オンにすると 3 つを選べる
export const オフ: Story = { decorators: [withApi(projectRoutes(base))] };

export const オン: Story = { decorators: [withApi(projectRoutes({ ...base, autofix: enabled }))] };

// 選んだエージェントが見られない・連絡先の人が書けなくなった
export const 警告あり: Story = {
  decorators: [
    withApi(
      projectRoutes({ ...base, autofix: { ...enabled, warnings: ["agent_not_visible", "contact_cannot_write"] } }),
    ),
  ],
};

// 保存すると 409(同じリポジトリをほかのプロジェクトが直している)。通知はアプリの枠が出す
export const 保存失敗: Story = {
  decorators: [
    withApi({
      ...projectRoutes(base),
      PUT: {
        ...projectRoutes(base).PUT,
        [settingsPath]: () => Promise.reject(new ApiError(409, "conflict", "conflict")),
      },
    }),
  ],
};

// 作業するリポジトリがまだ無い
export const 空: Story = { decorators: [withApi(projectRoutes({ agents: sampleAgents }))] };

export const 管理できない: Story = {
  decorators: [withApi(projectRoutes({ ...base, autofix: { ...enabled, canManage: false } }))],
};

export const 読み込み失敗: Story = {
  decorators: [
    withApi({ ...projectRoutes(base), GET: { ...projectRoutes(base).GET, [settingsPath]: failingRoute } }),
  ],
};
