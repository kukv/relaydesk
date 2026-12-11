import type { Meta, StoryObj } from "@storybook/react-vite";
import { Chip } from "./Chip";
import { ColorDot } from "./ColorDot";

const meta: Meta<typeof Chip> = { title: "ui/Chip", component: Chip };
export default meta;

export const Tones: StoryObj<typeof Chip> = {
  render: () => (
    <div className="flex flex-wrap items-center gap-2 p-6">
      <Chip>
        <ColorDot color="#2563EB" />
        実装中
      </Chip>
      <Chip>backend</Chip>
      <Chip tone="accent" onRemove={() => {}}>
        担当者: 自分
      </Chip>
      <Chip onRemove={() => {}}>バグ</Chip>
    </div>
  ),
};
