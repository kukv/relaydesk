import type { Meta, StoryObj } from "@storybook/react-vite";
import { MoreHorizontal } from "lucide-react";
import { IconButton } from "./IconButton";
import { Menu } from "./Menu";

const meta: Meta<typeof Menu> = { title: "ui/Menu", component: Menu };
export default meta;

export const ショートカット付き: StoryObj<typeof Menu> = {
  render: () => (
    <div className="p-6">
      <Menu
        trigger={<IconButton label="その他の操作" icon={<MoreHorizontal aria-hidden="true" className="size-4" strokeWidth={1.8} />} />}
        items={[
          { label: "ステータスを変える", shortcut: "S", onSelect: () => {} },
          { label: "担当者を変える", shortcut: "A", onSelect: () => {} },
          { label: "リンクをコピー", onSelect: () => {} },
          {
            label: "関連を追加",
            items: [
              { label: "ブロックしている", onSelect: () => {} },
              { label: "関連", onSelect: () => {} },
            ],
          },
          "separator",
          { label: "削除", onSelect: () => {}, danger: true },
        ]}
      />
    </div>
  ),
};
