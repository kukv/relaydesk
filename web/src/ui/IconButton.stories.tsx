import type { Meta, StoryObj } from "@storybook/react-vite";
import { Ellipsis, Plus, X } from "lucide-react";
import { IconButton } from "./IconButton";

const meta: Meta<typeof IconButton> = { title: "ui/IconButton", component: IconButton };
export default meta;

export const Sizes: StoryObj<typeof IconButton> = {
  render: () => (
    <div className="flex items-center gap-2 p-6">
      <IconButton label="その他の操作" icon={<Ellipsis aria-hidden="true" className="size-4" strokeWidth={1.8} />} />
      <IconButton label="閉じる" size="sm" icon={<X aria-hidden="true" className="size-4" strokeWidth={1.8} />} />
      <IconButton label="無効" disabled icon={<Ellipsis aria-hidden="true" className="size-4" strokeWidth={1.8} />} />
      <IconButton label="新規タスク" size="fab" icon={<Plus aria-hidden="true" className="size-5" strokeWidth={2} />} />
    </div>
  ),
};
