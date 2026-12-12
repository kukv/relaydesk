import type { Meta, StoryObj } from "@storybook/react-vite";
import { StatusIcon } from "./StatusIcon";

const meta: Meta<typeof StatusIcon> = { title: "ui/StatusIcon", component: StatusIcon };
export default meta;

const cases = [
  ["backlog", "#94A3B8", "Backlog"],
  ["not_started", "#64748B", "ToDo"],
  ["in_progress", "#CA8A04", "In Progress"],
  ["on_hold", "#9333EA", "On Hold"],
  ["in_review", "#16A34A", "In Review"],
  ["done", "#2563EB", "Done"],
  ["canceled", "#9CA3AF", "Cancel"],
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
