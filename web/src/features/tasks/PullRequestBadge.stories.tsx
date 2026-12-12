import type { Meta, StoryObj } from "@storybook/react-vite";
import { PullRequestBadge } from "./PullRequestBadge";

const meta: Meta<typeof PullRequestBadge> = {
  title: "features/PullRequestBadge",
  component: PullRequestBadge,
  decorators: [(Story) => <div className="bg-surface p-4">{Story()}</div>],
};
export default meta;

type Story = StoryObj<typeof PullRequestBadge>;

// オープンがあれば緑
export const オープン: Story = { args: { counts: { open: 1, draft: 1, merged: 1, closed: 0 } } };

// オープンが無くドラフトがあれば灰
export const ドラフト: Story = { args: { counts: { open: 0, draft: 2, merged: 1, closed: 0 } } };

// マージ済み(紫のトークンが無いので藍)
export const マージ済み: Story = { args: { counts: { open: 0, draft: 0, merged: 3, closed: 1 } } };

// クローズだけなら赤
export const クローズ: Story = { args: { counts: { open: 0, draft: 0, merged: 0, closed: 1 } } };

// 0 件なら何も出さない
export const なし: Story = { args: { counts: { open: 0, draft: 0, merged: 0, closed: 0 } } };
