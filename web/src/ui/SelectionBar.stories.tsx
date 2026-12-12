import type { Meta, StoryObj } from "@storybook/react-vite";
import { Button } from "./Button";
import { SelectionBar } from "./SelectionBar";

const meta: Meta<typeof SelectionBar> = { title: "ui/SelectionBar", component: SelectionBar };
export default meta;

export const WithActions: StoryObj<typeof SelectionBar> = {
  render: () => (
    <div className="h-64 p-6">
      <SelectionBar count={3} onClear={() => {}}>
        <Button variant="secondary">ステータス</Button>
        <Button variant="secondary">担当者</Button>
        <Button variant="secondary">削除</Button>
      </SelectionBar>
    </div>
  ),
};
