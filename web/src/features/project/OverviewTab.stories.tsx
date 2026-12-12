import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute } from "../../testing/fakeApi";
import { projectRoutes } from "../../testing/projectRoutes";
import { sampleMembers, sampleProject, sampleTeams, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { OverviewTab } from "./OverviewTab";

const meta: Meta<typeof OverviewTab> = {
  title: "features/OverviewTab",
  component: OverviewTab,
  args: { workspaceId: sampleWorkspace.id, projectId: sampleProject.id },
};
export default meta;

type Story = StoryObj<typeof OverviewTab>;

export const 公開: Story = { decorators: [withApi(projectRoutes())] };

export const オーナー以外: Story = { decorators: [withApi(projectRoutes({ myRole: "participant" }))] };

export const 非公開: Story = {
  decorators: [
    withApi(
      projectRoutes({
        project: {
          visibility: "private",
          participants: [
            ...sampleProject.participants,
            { kind: "team", id: sampleTeams[0].id },
            { kind: "user", id: sampleMembers[2].principal.id },
          ],
        },
      }),
    ),
  ],
};

export const 説明と期間なし: Story = {
  decorators: [withApi(projectRoutes({ project: { description: "", startDate: undefined, endDate: undefined } }))],
};

export const 読み込み失敗: Story = {
  decorators: [
    withApi({ ...projectRoutes(), GET: { ...projectRoutes().GET, "/api/workspaces/{workspaceId}/members": failingRoute } }),
  ],
};
