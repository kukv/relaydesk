import type { Meta, StoryObj } from "@storybook/react-vite";
import { sampleLabels, sampleTasks } from "../../testing/samples";
import { TaskCard } from "./TaskCard";

const [, task2, , , task5] = sampleTasks;

const meta: Meta<typeof TaskCard> = {
  title: "features/TaskCard",
  component: TaskCard,
  args: {
    task: task2,
    href: "#",
    onOpen: () => {},
    labels: [sampleLabels[1]],
    assignees: [{ kind: "user", name: "鈴木 一郎" }],
    childCount: { done: 0, total: 1 },
    due: { text: "12/20", overdue: false },
  },
  decorators: [
    (Story) => (
      <div className="w-60 bg-side p-2">
        <Story />
      </div>
    ),
  ],
};
export default meta;

type Story = StoryObj<typeof TaskCard>;

export const 通常: Story = {};

export const 期限切れ: Story = { args: { due: { text: "12/20", overdue: true } } };

export const 最小: Story = {
  args: { task: task5, labels: [], assignees: [], childCount: undefined, due: undefined },
};

// ドラッグ中に指に付いてくるカード
export const ドラッグ中: Story = { args: { variant: "lifted", href: undefined } };

// ドラッグ中の元の位置
export const 元の位置: Story = { args: { variant: "placeholder" } };
