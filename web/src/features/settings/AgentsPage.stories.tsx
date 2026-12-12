import type { Meta, StoryObj } from "@storybook/react-vite";
import { AgentsPage } from "./AgentsPage";

const meta: Meta<typeof AgentsPage> = { title: "features/AgentsPage", component: AgentsPage };
export default meta;

type Story = StoryObj<typeof AgentsPage>;

export const Default: Story = {};
