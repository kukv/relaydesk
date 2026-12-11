import type { Meta, StoryObj } from "@storybook/react-vite";
import { ShortcutHelpDialog } from "./ShortcutHelpDialog";

const meta: Meta<typeof ShortcutHelpDialog> = {
  title: "app/ShortcutHelpDialog",
  component: ShortcutHelpDialog,
  args: { open: true, onOpenChange: () => {} },
};
export default meta;

type Story = StoryObj<typeof ShortcutHelpDialog>;

export const Default: Story = {};
