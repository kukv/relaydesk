import type { Meta, StoryObj } from "@storybook/react-vite";
import { Kbd } from "./Kbd";

const meta: Meta<typeof Kbd> = { title: "ui/Kbd", component: Kbd };
export default meta;

export const Keys: StoryObj<typeof Kbd> = {
  render: () => (
    <div className="flex items-center gap-2 p-6">
      {["C", "J", "K", "/", "?", "Esc", "⌘↵"].map((k) => (
        <Kbd key={k}>{k}</Kbd>
      ))}
    </div>
  ),
};
