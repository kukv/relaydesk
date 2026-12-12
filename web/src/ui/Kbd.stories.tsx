import type { Meta, StoryObj } from "@storybook/react-vite";
import { Button } from "./Button";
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

// primary ボタンの上(読み上げはボタンの aria-keyshortcuts に任せ、kbd は隠す)
export const OnAccent: StoryObj<typeof Kbd> = {
  render: () => (
    <div className="p-6">
      <Button variant="primary" size="sm" aria-keyshortcuts="C">
        新規タスク
        <span aria-hidden="true">
          <Kbd tone="onAccent">C</Kbd>
        </span>
      </Button>
    </div>
  ),
};
