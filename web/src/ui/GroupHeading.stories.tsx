import type { Meta, StoryObj } from "@storybook/react-vite";
import { ColorDot } from "./ColorDot";
import { GroupHeading } from "./GroupHeading";
import { StatusIcon } from "./StatusIcon";

const meta: Meta<typeof GroupHeading> = { title: "ui/GroupHeading", component: GroupHeading };
export default meta;

export const 種類: StoryObj<typeof GroupHeading> = {
  render: () => (
    <div className="flex w-96 flex-col gap-4 bg-ground p-6">
      <GroupHeading icon={<StatusIcon category="in_progress" color="#2563eb" size={14} />} label="In Progress" count={3} />
      <GroupHeading icon={<ColorDot color="#dc2626" />} label="高" count={2} />
      <GroupHeading label="未設定" count={0} />
      <div className="overflow-hidden rounded-card border border-line bg-surface">
        <GroupHeading
          variant="bar"
          icon={<StatusIcon category="not_started" color="#64748b" size={14} />}
          label="ToDo"
          count={5}
        />
      </div>
    </div>
  ),
};
