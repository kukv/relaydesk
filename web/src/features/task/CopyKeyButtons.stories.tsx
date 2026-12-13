import type { Meta, StoryObj } from "@storybook/react-vite";
import { CopyKeyButtons } from "./CopyKeyButtons";

const meta: Meta<typeof CopyKeyButtons> = {
  title: "features/CopyKeyButtons",
  component: CopyKeyButtons,
  args: { taskKey: "MDPJ-20", title: "Login screen rewrite" },
  decorators: [(Story) => <div className="flex items-center gap-1 bg-surface p-6">{Story()}</div>],
};
export default meta;

type Story = StoryObj<typeof CopyKeyButtons>;

export const 通常: Story = {};

// 英数字が無いタイトルのブランチ名はキーだけになる
export const 日本語のタイトル: Story = { args: { title: "ログイン画面" } };
