import type { Meta, StoryObj } from "@storybook/react-vite";
import { Tabs } from "./Tabs";

const meta: Meta<typeof Tabs> = { title: "ui/Tabs", component: Tabs };
export default meta;

export const プロジェクト: StoryObj<typeof Tabs> = {
  render: () => (
    <div className="p-6">
      <Tabs
        value="tasks"
        items={[
          { value: "overview", label: "概要", href: "#overview" },
          { value: "tasks", label: "タスク", href: "#tasks" },
          { value: "milestones", label: "マイルストーン", href: "#milestones" },
          { value: "context", label: "コンテキスト", href: "#context" },
        ]}
      />
    </div>
  ),
};
