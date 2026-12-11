import type { Meta, StoryObj } from "@storybook/react-vite";
import { Avatar } from "./Avatar";
import { Bubble } from "./Bubble";

const meta: Meta<typeof Bubble> = { title: "ui/Bubble", component: Bubble };
export default meta;

type Story = StoryObj<typeof Bubble>;

export const 通常: Story = {
  render: () => (
    <div className="flex max-w-xl flex-col gap-3.5 bg-surface p-6">
      <div className="flex gap-2.5">
        <Avatar kind="user" name="田中" size="lg" />
        <Bubble>
          <span className="text-ui font-semibold">田中</span>
          <p className="m-0 text-sm">これの実装をお願い。分けたほうがよければ提案して。</p>
        </Bubble>
      </div>
      <div className="flex gap-2.5">
        <Avatar kind="agent" name="coder" size="lg" />
        <Bubble>
          <span className="text-ui font-semibold">coder</span>
          <p className="m-0 text-sm">
            DB・API・画面・一覧の 4 層にまたがるため、5 つの子タスクに分けることを提案します。承認されたら子タスクを作ります。
          </p>
        </Bubble>
      </div>
    </div>
  ),
};
