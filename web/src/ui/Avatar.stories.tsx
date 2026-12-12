import type { Meta, StoryObj } from "@storybook/react-vite";
import { Avatar } from "./Avatar";

const meta: Meta<typeof Avatar> = { title: "ui/Avatar", component: Avatar };
export default meta;

const people = [
  ["user", "田中"],
  ["team", "基盤チーム"],
  ["agent", "@coder"],
  ["rule", "ルール「親タスクが…」"],
] as const;

export const Kinds: StoryObj<typeof Avatar> = {
  render: () => (
    <div className="flex flex-col gap-3 p-6">
      {(["sm", "md", "lg"] as const).map((size) => (
        <div key={size} className="flex items-center gap-4">
          {people.map(([kind, name]) => (
            <span key={kind} className="inline-flex items-center gap-1.5">
              <Avatar kind={kind} name={name} size={size} />
              {name}
            </span>
          ))}
        </div>
      ))}
    </div>
  ),
};
