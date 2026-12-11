import type { Meta, StoryObj } from "@storybook/react-vite";
import { Button } from "./Button";

const variants = [
  ["primary", "保存"],
  ["secondary", "キャンセル"],
  ["ghost", "詳細"],
  ["danger", "削除"],
] as const;

const meta: Meta<typeof Button> = { title: "ui/Button", component: Button };
export default meta;

export const Variants: StoryObj<typeof Button> = {
  render: () => (
    <div className="grid grid-cols-[64px_repeat(4,max-content)] items-center gap-2 p-6">
      {variants.map(([variant, text]) => (
        <div key={variant} className="contents">
          <span className="text-xs text-ink-sub">{variant}</span>
          <Button variant={variant}>{text}</Button>
          <Button variant={variant} disabled>
            {text}
          </Button>
          <Button variant={variant} loading>
            {text}
          </Button>
          <Button variant={variant} size="sm">
            {text}
          </Button>
        </div>
      ))}
    </div>
  ),
};
