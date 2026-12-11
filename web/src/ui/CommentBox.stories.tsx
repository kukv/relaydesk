import type { Meta, StoryObj } from "@storybook/react-vite";
import { Button } from "./Button";
import { CommentBox } from "./CommentBox";
import { Kbd } from "./Kbd";

const meta: Meta<typeof CommentBox> = { title: "ui/CommentBox", component: CommentBox };
export default meta;

type Story = StoryObj<typeof CommentBox>;

const actions = (sending: boolean) => (
  <>
    <span aria-hidden="true" className="flex items-center gap-0.5">
      <Kbd>⌘</Kbd>
      <Kbd>Enter</Kbd>
    </span>
    <Button variant="primary" size="sm" loading={sending}>
      送信
    </Button>
  </>
);

export const 通常: Story = {
  render: () => (
    <div className="flex max-w-xl bg-surface p-6">
      <CommentBox label="コメント" placeholder="コメントを書く" hint="Markdown · @ でメンション" actions={actions(false)} />
    </div>
  ),
};

export const 送信中: Story = {
  render: () => (
    <div className="flex max-w-xl bg-surface p-6">
      <CommentBox
        label="コメント"
        readOnly
        defaultValue="B でいいと思う。"
        hint="Markdown · @ でメンション"
        actions={actions(true)}
      />
    </div>
  ),
};
