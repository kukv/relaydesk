import type { Meta, StoryObj } from "@storybook/react-vite";
import { WorkflowTab } from "./WorkflowTab";

const meta: Meta<typeof WorkflowTab> = { title: "features/WorkflowTab", component: WorkflowTab };
export default meta;

type Story = StoryObj<typeof WorkflowTab>;

export const Default: Story = {};
