import type { Meta, StoryObj } from "@storybook/react-vite";
import {
  sampleLabels,
  sampleMembers,
  sampleProject,
  sampleStatuses,
  sampleTasks,
  sampleTeams,
  sampleWorkspace,
} from "../../testing/samples";
import { userEvent, within } from "storybook/test";
import { withApi } from "../../testing/StoryProviders";
import { BulkActionBar } from "./BulkActionBar";

const meta: Meta<typeof BulkActionBar> = {
  title: "features/BulkActionBar",
  component: BulkActionBar,
  args: {
    workspaceId: sampleWorkspace.id,
    projectId: sampleProject.id,
    tasks: sampleTasks.slice(1, 3),
    ctx: { statuses: sampleStatuses, labels: sampleLabels, members: sampleMembers, teams: sampleTeams },
    onClear: () => {},
  },
  decorators: [withApi({})],
};
export default meta;

type Story = StoryObj<typeof BulkActionBar>;

// sampleTasks の 2 件を選んだ状態
export const 二件選択: Story = {};

// 担当者のメニューを開いた状態(2 件とも持つ担当者に印が付く)
export const 担当者を開く: Story = {
  play: async ({ canvasElement }) => {
    await userEvent.click(within(canvasElement).getByRole("button", { name: "担当者" }));
  },
};

// 期限の枠を開いた状態
export const 期限を開く: Story = {
  play: async ({ canvasElement }) => {
    await userEvent.click(within(canvasElement).getByRole("button", { name: "期限" }));
  },
};

// 選んだどれにも期限が無いと「期限を消す」は押せない
export const 期限の無いタスクで期限を開く: Story = {
  args: { tasks: sampleTasks.slice(1, 3).map((t) => ({ ...t, dueDate: undefined })) },
  play: 期限を開く.play,
};
