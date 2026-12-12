import type { Meta, StoryObj } from "@storybook/react-vite";
import { projectRoutes } from "../../testing/projectRoutes";
import { sampleStatuses, sampleTasks, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { Button } from "../../ui/Button";
import { StatusMenu } from "./StatusMenu";

const meta: Meta<typeof StatusMenu> = {
  title: "features/StatusMenu",
  component: StatusMenu,
  args: {
    workspaceId: sampleWorkspace.id,
    task: sampleTasks[1],
    statuses: sampleStatuses,
    onChange: () => {},
    trigger: (
      <Button variant="secondary" size="sm">
        ステータスを変える
      </Button>
    ),
  },
  decorators: [withApi(projectRoutes())],
};
export default meta;

type Story = StoryObj<typeof StatusMenu>;

// 「Duplicate」を選ぶと重複元を選ぶダイアログが開く
export const 通常: Story = {};

export const 開いた状態: Story = { args: { open: true } };
