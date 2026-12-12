import type { Meta, StoryObj } from "@storybook/react-vite";
import {
  sampleLabels,
  sampleMembers,
  sampleProject,
  sampleStatuses,
  sampleTasks,
  sampleTeams,
  sampleWorkspace,
} from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { BulkActionBar } from "./BulkActionBar";

const meta: Meta<typeof BulkActionBar> = {
  title: "features/BulkActionBar",
  component: BulkActionBar,
  args: {
    workspaceId: sampleWorkspace.id,
    projectId: sampleProject.id,
    tasks: sampleTasks.slice(1, 3),
    ctx: { statuses: sampleStatuses, labels: sampleLabels, members: sampleMembers, teams: sampleTeams },
    onClear: () => {},
  },
  decorators: [withApi({})],
};
export default meta;

type Story = StoryObj<typeof BulkActionBar>;

// sampleTasks の 2 件を選んだ状態
export const 二件選択: Story = {};
