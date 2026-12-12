import type { Meta, StoryObj } from "@storybook/react-vite";
import { projectRoutes } from "../../testing/projectRoutes";
import {
  sampleLabels,
  sampleMembers,
  sampleMilestones,
  sampleProject,
  sampleProperties,
  sampleStatuses,
  sampleTasks,
  sampleTeams,
  sampleWorkspace,
} from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { ListView } from "./ListView";
import { defaultViewState, type ViewContext } from "./view";

const [priority, estimate] = sampleProperties;

const ctx: ViewContext = {
  statuses: sampleStatuses,
  members: sampleMembers,
  teams: sampleTeams,
  labels: sampleLabels,
  milestones: sampleMilestones,
  properties: [priority, estimate],
  // WEB-2 の期限(12/20)が過ぎた日にする
  today: "2026-12-21",
};

const meta: Meta<typeof ListView> = {
  title: "features/ListView",
  component: ListView,
  args: {
    workspaceId: sampleWorkspace.id,
    projectId: sampleProject.id,
    tasks: sampleTasks,
    ctx,
    state: defaultViewState,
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

type Story = StoryObj<typeof ListView>;

export const 通常: Story = {};

// GitHub 連携が有効なときの PR の印(WEB-2 はオープンがあるので緑、WEB-3 はマージ済みだけ)
const withPullRequests = sampleTasks.map((t) =>
  t.key === "WEB-2"
    ? { ...t, pullRequests: { open: 1, draft: 0, merged: 1, closed: 0 } }
    : t.key === "WEB-3"
      ? { ...t, pullRequests: { open: 0, draft: 0, merged: 1, closed: 0 } }
      : t,
);
export const PRの印: Story = { args: { tasks: withPullRequests, showPullRequests: true } };

export const 担当者でグループ: Story = { args: { state: { ...defaultViewState, group: "assignee" } } };

export const 閲覧のみ: Story = { args: { canEdit: false } };

export const 条件に合わない: Story = {
  args: { state: { ...defaultViewState, filter: { labelIds: ["none"] } } },
};

export const スマホ: Story = { globals: { viewport: { value: "mobile", isRotated: false } } };
