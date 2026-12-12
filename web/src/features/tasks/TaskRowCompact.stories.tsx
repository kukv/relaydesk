import type { Meta, StoryObj } from "@storybook/react-vite";
import { sampleLabels, sampleStatuses, sampleTasks } from "../../testing/samples";
import { TaskRowCompact } from "./TaskRowCompact";

const [, task2, , , task5] = sampleTasks;

const meta: Meta<typeof TaskRowCompact> = {
  title: "features/TaskRowCompact",
  component: TaskRowCompact,
  args: {
    task: task2,
    href: "#",
    onOpen: () => {},
    status: sampleStatuses[2],
    labels: [sampleLabels[1]],
    assignees: [{ kind: "user", name: "鈴木 一郎" }],
    childCount: { done: 0, total: 1 },
    due: { text: "12/20", overdue: false },
  },
  decorators: [
    (Story) => (
      <div className="w-[390px] overflow-hidden rounded-card border border-line bg-surface">
        <Story />
      </div>
    ),
  ],
};
export default meta;

type Story = StoryObj<typeof TaskRowCompact>;

export const 通常: Story = {};

export const 期限切れ: Story = { args: { due: { text: "12/20", overdue: true } } };

// 紐づいた PR がある(オープンがあるので緑)
export const PRあり: Story = { args: { pullRequests: { open: 1, draft: 0, merged: 1, closed: 0 } } };

// PR だけがある行も 3 段目に出す
export const PRだけ: Story = {
  args: {
    task: task5,
    labels: [],
    assignees: [],
    childCount: undefined,
    due: undefined,
    pullRequests: { open: 0, draft: 0, merged: 1, closed: 0 },
  },
};

// 担当者・子タスク・期限が無い行は 2 段
export const 最小: Story = {
  args: { task: task5, status: sampleStatuses[0], labels: [], assignees: [], childCount: undefined, due: undefined },
};
