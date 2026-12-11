import type { Meta, StoryObj } from "@storybook/react-vite";
import { ProjectMark } from "./ProjectMark";

const meta: Meta<typeof ProjectMark> = { title: "ui/ProjectMark", component: ProjectMark };
export default meta;

// マイタスクの表の ID の欄(見本 A-mytasks)
export const 通常: StoryObj<typeof ProjectMark> = {
  render: () => (
    <span className="flex items-center gap-1.5 p-6 text-ui text-ink-sub tabular-nums">
      <ProjectMark />
      WEB-2
    </span>
  ),
};
