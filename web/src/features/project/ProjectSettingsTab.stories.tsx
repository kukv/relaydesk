import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute } from "../../testing/fakeApi";
import { projectRoutes } from "../../testing/projectRoutes";
import {
  sampleAgents,
  sampleProject,
  sampleServiceAccount,
  sampleTeams,
  sampleWorkRepositories,
  sampleWorkspace,
} from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { ProjectSettingsTab } from "./ProjectSettingsTab";

const meta: Meta<typeof ProjectSettingsTab> = {
  title: "features/ProjectSettingsTab",
  component: ProjectSettingsTab,
  args: { workspaceId: sampleWorkspace.id, projectId: sampleProject.id },
};
export default meta;

type Story = StoryObj<typeof ProjectSettingsTab>;

export const 公開: Story = { decorators: [withApi(projectRoutes())] };

// 非公開なら参加者の欄が出る
export const 非公開: Story = {
  decorators: [
    withApi(
      projectRoutes({
        project: {
          visibility: "private",
          participants: [
            ...sampleProject.participants,
            { kind: "team", id: sampleTeams[0].id },
            { kind: "agent", id: sampleAgents[0].id },
          ],
        },
        agents: sampleAgents,
      }),
    ),
  ],
};

// 自動修正をオンにした非公開のプロジェクト。サービスアカウントは「サービスアカウント」の印で出て、外せない
export const 自動修正あり: Story = {
  decorators: [
    withApi(
      projectRoutes({
        project: {
          visibility: "private",
          participants: [...sampleProject.participants, { kind: "user", id: sampleServiceAccount.principal.id }],
        },
        agents: sampleAgents,
        serviceAccount: sampleServiceAccount,
        workRepositories: sampleWorkRepositories,
        autofix: {
          enabled: true,
          workRepositoryId: sampleWorkRepositories[0].id,
          agentId: sampleAgents[0].id,
          contactUserId: sampleProject.ownerId,
          enabledAt: "2026-12-19T10:00:00Z",
        },
      }),
    ),
  ],
};

// 作業するリポジトリを登録した状態(イメージが空の行は「既定」)
export const リポジトリあり: Story = {
  decorators: [withApi(projectRoutes({ workRepositories: sampleWorkRepositories }))],
};

// アーカイブの節は解除の操作になる
export const アーカイブ済み: Story = { decorators: [withApi(projectRoutes({ project: { archived: true } }))] };

export const オーナーでない: Story = { decorators: [withApi(projectRoutes({ myRole: "participant" }))] };

export const 読み込み失敗: Story = {
  decorators: [
    withApi({ ...projectRoutes(), GET: { ...projectRoutes().GET, "/api/workspaces/{workspaceId}/members": failingRoute } }),
  ],
};

// 共通のプロパティも専用のプロパティも無い
export const プロパティなし: Story = {
  decorators: [
    withApi({
      ...projectRoutes(),
      GET: { ...projectRoutes().GET, "/api/workspaces/{workspaceId}/projects/{projectId}/properties": () => ({ data: [] }) },
    }),
  ],
};
