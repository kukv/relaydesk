import * as RadixMenu from "@radix-ui/react-dropdown-menu";
import { Check, ChevronRight } from "lucide-react";
import { useState, type ReactNode } from "react";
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
  // items を渡すと、選ぶと同じ枠の中身を 2 段目の項目に置き換える項目になる
  | { label: string; items: { label: string; onSelect: () => void }[] }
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
    "flex h-8 cursor-default items-center gap-2 rounded-control px-2 outline-none select-none max-[839px]:h-11 data-[highlighted]:bg-ink/6",
    danger && "text-danger-ink",
  );
}

// 選んだ項目が外れてフォーカスが body に落ちる前に、2 段目の先頭へ移す
const focusOnMount = (el: HTMLElement | null) => el?.focus();

// 見本 5 節「メニュー」: 行 32px(スマホはタップ対象 44px)、ショートカットを右に Kbd で出す
export function Menu({ trigger, items, open, onOpenChange }: Props) {
  return (
    <RadixMenu.Root open={open} onOpenChange={onOpenChange}>
      <RadixMenu.Trigger asChild>{trigger}</RadixMenu.Trigger>
      <RadixMenu.Portal>
        <RadixMenu.Content
          align="start"
          sideOffset={4}
          // 画面に収まらない数の項目は中でスクロールする
          className="z-50 max-h-(--radix-dropdown-menu-content-available-height) min-w-[200px] overflow-y-auto rounded-card border border-line bg-surface p-1 text-ui text-ink shadow-menu"
        >
          <MenuBody items={items} />
        </RadixMenu.Content>
      </RadixMenu.Portal>
    </RadixMenu.Root>
  );
}

// メニューの中身。2 段目を開いているかはここで持つ。閉じると Radix が中身ごと外すので、開き直すと必ず 1 段目から始まる
function MenuBody({ items }: { items: MenuItem[] }) {
  // 2 段目を開いている項目の label
  const [opened, setOpened] = useState<string | null>(null);
  const parent = items.find((item) => item !== "separator" && "items" in item && item.label === opened);
  if (parent !== undefined && parent !== "separator" && "items" in parent) {
    return parent.items.map((sub, i) => (
      <RadixMenu.Item
        key={`sub-${sub.label}`}
        ref={i === 0 ? focusOnMount : undefined}
        onSelect={sub.onSelect}
        className={itemClass(false)}
      >
        {sub.label}
      </RadixMenu.Item>
    ));
  }
  return items.map((item, i) =>
    item === "separator" ? (
      <RadixMenu.Separator key={`separator-${i}`} className="my-1 h-px bg-line-soft" />
    ) : "items" in item ? (
      <RadixMenu.Item
        key={item.label}
        aria-haspopup="menu"
        onSelect={(e) => {
          // 閉じずに中身だけを替える
          e.preventDefault();
          setOpened(item.label);
        }}
        className={itemClass(false)}
      >
        <span className="flex-1">{item.label}</span>
        <ChevronRight aria-hidden="true" className="size-3.5 shrink-0 text-ink-sub" strokeWidth={2} />
      </RadixMenu.Item>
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
  );
}
