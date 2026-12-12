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

// PR の印の色: オープン(緑)・ドラフト(灰)・マージ済み(紫の代わりの藍)・クローズ(赤)
export const PRオープン: Story = { args: { pullRequests: { open: 1, draft: 1, merged: 1, closed: 0 } } };
export const PRドラフト: Story = { args: { pullRequests: { open: 0, draft: 1, merged: 0, closed: 1 } } };
export const PRマージ済み: Story = { args: { pullRequests: { open: 0, draft: 0, merged: 2, closed: 1 } } };
export const PRクローズ: Story = { args: { pullRequests: { open: 0, draft: 0, merged: 0, closed: 1 } } };

export const 最小: Story = {
  args: { task: task5, labels: [], assignees: [], childCount: undefined, due: undefined },
};

// ドラッグ中に指に付いてくるカード
export const ドラッグ中: Story = { args: { variant: "lifted", href: undefined } };

// ドラッグ中の元の位置
export const 元の位置: Story = { args: { variant: "placeholder" } };
