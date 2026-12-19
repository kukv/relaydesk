import type { Meta, StoryObj } from "@storybook/react-vite";
import { ApiError } from "../../api/client";
import { failingRoute, pendingRoute } from "../../testing/fakeApi";
import { projectRoutes } from "../../testing/projectRoutes";
import { sampleProject, sampleWorkRepositories, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { ImportIssueDialog } from "./ImportIssueDialog";

const issuesPath = "/api/workspaces/{workspaceId}/projects/{projectId}/work-repositories/{repositoryId}/issues";

const meta: Meta<typeof ImportIssueDialog> = {
  title: "features/ImportIssueDialog",
  component: ImportIssueDialog,
  args: {
    workspaceId: sampleWorkspace.id,
    projectId: sampleProject.id,
    open: true,
    onOpenChange: () => {},
    onOpenTask: () => {},
  },
};
export default meta;

type Story = StoryObj<typeof ImportIssueDialog>;

export const 通常: Story = {
  decorators: [withApi(projectRoutes({ workRepositories: [sampleWorkRepositories[0]] }))],
};

export const リポジトリが複数: Story = {
  decorators: [withApi(projectRoutes({ workRepositories: sampleWorkRepositories }))],
};

export const リポジトリなし: Story = { decorators: [withApi(projectRoutes({ workRepositories: [] }))] };

export const Issueなし: Story = {
  decorators: [withApi(projectRoutes({ workRepositories: [sampleWorkRepositories[0]], issues: [] }))],
};

export const 読み込み中: Story = {
  decorators: [
    withApi({
      ...projectRoutes({ workRepositories: [sampleWorkRepositories[0]] }),
      GET: { ...projectRoutes({ workRepositories: [sampleWorkRepositories[0]] }).GET, [issuesPath]: pendingRoute },
    }),
  ],
};

export const 読み込み失敗: Story = {
  decorators: [
    withApi({
      ...projectRoutes({ workRepositories: [sampleWorkRepositories[0]] }),
      GET: { ...projectRoutes({ workRepositories: [sampleWorkRepositories[0]] }).GET, [issuesPath]: failingRoute },
    }),
  ],
};

// 権限が未承認のとき(GitHub の App の設定で Issues を Read-only にして承認する)
export const 権限なし: Story = {
  decorators: [
    withApi({
      ...projectRoutes({ workRepositories: [sampleWorkRepositories[0]] }),
      GET: {
        ...projectRoutes({ workRepositories: [sampleWorkRepositories[0]] }).GET,
        [issuesPath]: () => Promise.reject(new ApiError(400, "validation", "validation: github issues permission not granted")),
      },
    }),
  ],
};
