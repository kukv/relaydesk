import type { Meta, StoryObj } from "@storybook/react-vite";
import { sampleStatuses, sampleTasks } from "../../testing/samples";
import { LinkTaskDialog } from "./LinkTaskDialog";

const meta: Meta<typeof LinkTaskDialog> = {
  title: "features/LinkTaskDialog",
  component: LinkTaskDialog,
  args: {
    title: "既存のタスクを子タスクにする",
    placeholder: "子タスクにするタスクを探す…",
    candidates: sampleTasks,
    statuses: sampleStatuses,
    onClose: () => {},
    onSelect: () => {},
  },
};
export default meta;

type Story = StoryObj<typeof LinkTaskDialog>;

export const 通常: Story = {};

export const 空: Story = { args: { candidates: [] } };
