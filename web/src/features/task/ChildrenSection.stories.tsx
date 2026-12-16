import type { Meta, StoryObj } from "@storybook/react-vite";
import { projectRoutes } from "../../testing/projectRoutes";
import { sampleMembers, sampleStatuses, sampleTasks, sampleTeams, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { ChildrenSection } from "./ChildrenSection";

const [, parent] = sampleTasks;
// WEB-3 に加えて、完了した子タスクを 1 つ足す
const tasks = [...sampleTasks, { ...sampleTasks[0], id: "child-done", key: "WEB-6", parentId: parent.id }];

const meta: Meta<typeof ChildrenSection> = {
  title: "features/ChildrenSection",
  component: ChildrenSection,
  args: {
    workspaceId: sampleWorkspace.id,
    task: parent,
    tasks,
    statuses: sampleStatuses,
    members: sampleMembers,
    teams: sampleTeams,
    canEdit: true,
    onNavigate: () => {},
  },
  decorators: [withApi(projectRoutes()), (Story) => <div className="max-w-2xl bg-surface p-6">{Story()}</div>],
};
export default meta;

type Story = StoryObj<typeof ChildrenSection>;

export const 通常: Story = {};

export const 空: Story = { args: { task: sampleTasks[4] } };

export const 閲覧のみ: Story = { args: { canEdit: false } };

// キーが長くても折り返さず、枠からはみ出ない(キー列は一番長いキーに合わせる)
export const 長いキー: Story = {
  args: {
    tasks: [
      ...tasks,
      { ...sampleTasks[0], id: "child-long", key: "RELAYDESK-1234", title: "キーが長い子タスク", parentId: parent.id },
    ],
  },
};
