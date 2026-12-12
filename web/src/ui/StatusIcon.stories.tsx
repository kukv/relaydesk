import type { Meta, StoryObj } from "@storybook/react-vite";
import { StatusIcon } from "./StatusIcon";

const meta: Meta<typeof StatusIcon> = { title: "ui/StatusIcon", component: StatusIcon };
export default meta;

const cases = [
  ["not_started", "#64748B", "未着手"],
  ["in_progress", "#2563EB", "進行中"],
  ["in_review", "#D97706", "レビュー"],
  ["done", "#16A34A", "完了"],
  ["canceled", "#9CA3AF", "キャンセル"],
] as const;

export const Categories: StoryObj<typeof StatusIcon> = {
  render: () => (
    <div className="flex flex-wrap gap-4 p-6">
      {cases.map(([category, color, name]) => (
        <span key={category} className="inline-flex items-center gap-1.5">
          <StatusIcon category={category} color={color} />
          {name}
        </span>
      ))}
    </div>
  ),
};
