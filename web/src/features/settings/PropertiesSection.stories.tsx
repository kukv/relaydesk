import type { Meta, StoryObj } from "@storybook/react-vite";
import { projectRoutes } from "../../testing/projectRoutes";
import { sampleProject, sampleWorkspace } from "../../testing/samples";
import { settingsRoutes } from "../../testing/settingsRoutes";
import { withApi } from "../../testing/StoryProviders";
import { PropertiesSection } from "./PropertiesSection";

const meta: Meta<typeof PropertiesSection> = {
  title: "features/PropertiesSection",
  component: PropertiesSection,
  args: { workspaceId: sampleWorkspace.id, canEdit: true },
  decorators: [(Story) => <div className="max-w-3xl p-6">{Story()}</div>],
};
export default meta;

type Story = StoryObj<typeof PropertiesSection>;

// ワークスペース共通の定義(並べ替えのつまみあり)
export const ワークスペース: Story = { decorators: [withApi(settingsRoutes().routes)] };

export const ワークスペース_見るだけ: Story = { args: { canEdit: false }, decorators: [withApi(settingsRoutes().routes)] };

// プロジェクト専用の定義(並べ替えの API が無いのでつまみなし)
export const プロジェクト専用: Story = {
  args: { projectId: sampleProject.id },
  decorators: [withApi(projectRoutes())],
};
