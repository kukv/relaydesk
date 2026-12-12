import * as RadixMenu from "@radix-ui/react-dropdown-menu";
import { Check } from "lucide-react";
import type { ReactNode } from "react";
import { cx } from "./cx";
import { Kbd } from "./Kbd";

export type MenuItem =
  // checked を渡すと選択の印を付ける項目になる(テーマ・ワークスペースのように今の値を示すもの)
  // icon は名前の前に出す印(ステータスの色の点など)。key は同じ名前の項目を並べるときの React の key(省くと label)
  | {
      label: string;
      shortcut?: string;
      onSelect: () => void;
      danger?: boolean;
      checked?: boolean;
      icon?: ReactNode;
      key?: string;
    }
  | "separator";

type Props = {
  // ボタンの部品を 1 つ渡す(Radix が開閉の属性を付ける)
  trigger: ReactNode;
  items: MenuItem[];
  // 渡すと開閉を画面が持つ(ショートカットで開くとき)。省くと Radix が持つ
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
};

function itemClass(danger: boolean | undefined) {
  return cx(
    "flex h-8 cursor-default items-center gap-2 rounded-control px-2 outline-none select-none data-[highlighted]:bg-ink/6",
    danger && "text-danger-ink",
  );
}

// 見本 5 節「メニュー」: 行 32px、ショートカットを右に Kbd で出す
export function Menu({ trigger, items, open, onOpenChange }: Props) {
  return (
    <RadixMenu.Root open={open} onOpenChange={onOpenChange}>
      <RadixMenu.Trigger asChild>{trigger}</RadixMenu.Trigger>
      <RadixMenu.Portal>
        <RadixMenu.Content
          align="start"
          sideOffset={4}
          className="z-50 min-w-[200px] rounded-card border border-line bg-surface p-1 text-ui text-ink shadow-menu"
        >
          {items.map((item, i) =>
            item === "separator" ? (
              <RadixMenu.Separator key={`separator-${i}`} className="my-1 h-px bg-line-soft" />
            ) : item.checked !== undefined ? (
              <RadixMenu.CheckboxItem
                key={item.key ?? item.label}
                checked={item.checked}
                onSelect={item.onSelect}
                className={itemClass(item.danger)}
              >
                <span className="flex size-4 items-center justify-center">
                  <RadixMenu.ItemIndicator>
                    <Check aria-hidden="true" className="size-3.5" strokeWidth={2} />
                  </RadixMenu.ItemIndicator>
                </span>
                {item.icon}
                <span className="flex-1">{item.label}</span>
                {item.shortcut && <Kbd>{item.shortcut}</Kbd>}
              </RadixMenu.CheckboxItem>
            ) : (
              <RadixMenu.Item key={item.key ?? item.label} onSelect={item.onSelect} className={itemClass(item.danger)}>
                {item.icon}
                <span className="flex-1">{item.label}</span>
                {item.shortcut && <Kbd>{item.shortcut}</Kbd>}
              </RadixMenu.Item>
            ),
          )}
        </RadixMenu.Content>
      </RadixMenu.Portal>
    </RadixMenu.Root>
  );
}
