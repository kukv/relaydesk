import type { Meta, StoryObj } from "@storybook/react-vite";
import { LabelChip } from "./LabelChip";

const meta: Meta<typeof LabelChip> = { title: "ui/LabelChip", component: LabelChip };
export default meta;

export const Colors: StoryObj<typeof LabelChip> = {
  render: () => (
    <div className="flex flex-wrap items-center gap-2 p-6">
      <LabelChip name="バグ" color="#dc2626" />
      <LabelChip name="UI" color="#2563eb" />
      <LabelChip name="backend" color="#64748b" />
    </div>
  ),
};
