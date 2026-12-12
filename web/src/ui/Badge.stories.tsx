import type { Meta, StoryObj } from "@storybook/react-vite";
import { Badge } from "./Badge";

const meta: Meta<typeof Badge> = { title: "ui/Badge", component: Badge };
export default meta;

export const Tones: StoryObj<typeof Badge> = {
  render: () => (
    <div className="flex items-center gap-2 p-6">
      <Badge>3</Badge>
      <Badge>128</Badge>
      <Badge tone="neutral">12</Badge>
    </div>
  ),
};
