import type { Meta, StoryObj } from "@storybook/react-vite";
import { AvatarStack } from "./AvatarStack";

const meta: Meta<typeof AvatarStack> = { title: "ui/AvatarStack", component: AvatarStack };
export default meta;

const items = [
  { kind: "user" as const, name: "田中" },
  { kind: "user" as const, name: "佐藤" },
  { kind: "team" as const, name: "基盤チーム" },
  { kind: "agent" as const, name: "@coder" },
  { kind: "user" as const, name: "鈴木" },
];

export const Overflow: StoryObj<typeof AvatarStack> = {
  render: () => (
    <div className="flex flex-col gap-3 p-6">
      <AvatarStack items={items} max={3} />
      <AvatarStack items={items.slice(0, 2)} max={3} />
    </div>
  ),
};
