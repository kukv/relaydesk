import type { Meta, StoryObj } from "@storybook/react-vite";
import { ActionList } from "./ActionList";

const meta: Meta<typeof ActionList> = { title: "ui/ActionList", component: ActionList };
export default meta;

export const 項目: StoryObj<typeof ActionList> = {
  render: () => (
    <div className="m-6 w-60 rounded-card border border-line bg-surface p-1 shadow-menu">
      <ActionList
        items={["ステータス", "担当者", "ラベル", "マイルストーン", "期限"].map((label) => ({
          key: label,
          label,
          onSelect: () => {},
        }))}
      />
    </div>
  ),
};
