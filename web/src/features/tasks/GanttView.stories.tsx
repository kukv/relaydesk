import type { Meta, StoryObj } from "@storybook/react-vite";
import { projectRoutes } from "../../testing/projectRoutes";
import {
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
import { GanttView } from "./GanttView";
import { defaultViewState, type ViewContext } from "./view";

const [priority, estimate] = sampleProperties;

const ctx: ViewContext = {
  statuses: sampleStatuses,
  members: sampleMembers,
  teams: sampleTeams,
  labels: sampleLabels,
  milestones: sampleMilestones,
  properties: [priority, estimate],
  // WEB-4 の期限(12/12)が過ぎた日にする
  today: "2026-12-14",
};

const gantt = { ...defaultViewState, view: "gantt" as const };

// Story は一覧のキャッシュを持たないので、ドラッグで離すと PATCH は送るがバーは元に戻る(画面ではタスクのタブが取り直す)
const meta: Meta<typeof GanttView> = {
  title: "features/GanttView",
  component: GanttView,
  args: {
    workspaceId: sampleWorkspace.id,
    tasks: sampleTasks,
    ctx,
    state: gantt,
    canEdit: true,
    onOpenTask: () => {},
  },
  decorators: [
    withApi(projectRoutes()),
    (Story) => (
      <div className="bg-ground p-6">
        <Story />
      </div>
    ),
  ],
};
export default meta;

type Story = StoryObj<typeof GanttView>;

export const 週: Story = {};

export const 日: Story = { args: { state: { ...gantt, scale: "day" } } };

export const 月: Story = { args: { state: { ...gantt, scale: "month" } } };

export const 閲覧のみ: Story = { args: { canEdit: false } };

export const スマホ: Story = { globals: { viewport: { value: "mobile", isRotated: false } } };
