import type { Meta, StoryObj } from "@storybook/react-vite";
import { projectRoutes } from "../../testing/projectRoutes";
import {
  sampleActivities,
  sampleLabels,
  sampleMembers,
  sampleMilestones,
  sampleProperties,
  sampleStatuses,
  sampleTasks,
  sampleTeams,
  sampleWorkspace,
} from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { PropertiesPanel } from "./PropertiesPanel";

const meta: Meta<typeof PropertiesPanel> = {
  title: "features/PropertiesPanel",
  component: PropertiesPanel,
  args: {
    workspaceId: sampleWorkspace.id,
    task: sampleTasks[1],
    tasks: sampleTasks,
    canEdit: true,
    statuses: sampleStatuses,
    members: sampleMembers,
    teams: sampleTeams,
    labels: sampleLabels,
    milestones: sampleMilestones,
    properties: sampleProperties.slice(0, 2),
    activities: sampleActivities,
    onPatch: () => {},
    subscribed: true,
    onToggleSubscription: () => {},
    subscriptionPending: false,
  },
  decorators: [withApi(projectRoutes()), (Story) => <div className="w-80 bg-surface">{Story()}</div>],
};
export default meta;

type Story = StoryObj<typeof PropertiesPanel>;

export const 通常: Story = {};

export const 閲覧のみ: Story = { args: { canEdit: false, subscribed: false } };

// 子を持たないタスクだけが「親タスク」の行を出す(通常の WEB-2 は子を持つので出ない)
export const 子タスク: Story = { args: { task: sampleTasks[2] } };

// アクティビティを読み込んでいる間は最終更新者を「—」にする
export const 読み込み中: Story = { args: { activities: undefined, subscribed: undefined } };
