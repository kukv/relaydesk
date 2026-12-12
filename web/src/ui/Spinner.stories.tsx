import type { Meta, StoryObj } from "@storybook/react-vite";
import { Spinner } from "./Spinner";

const meta: Meta<typeof Spinner> = { title: "ui/Spinner", component: Spinner };
export default meta;

export const Default: StoryObj<typeof Spinner> = {
  render: () => (
    <div className="p-6 text-ink-sub">
      <Spinner />
    </div>
  ),
};
