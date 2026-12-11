import type { Meta, StoryObj } from "@storybook/react-vite";
import { projectRoutes } from "../../testing/projectRoutes";
import { sampleProject, sampleTeams, sampleWorkspace } from "../../testing/samples";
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
          participants: [...sampleProject.participants, { kind: "team", id: sampleTeams[0].id }],
        },
      }),
    ),
  ],
};

export const オーナーでない: Story = { decorators: [withApi(projectRoutes({ myRole: "participant" }))] };
