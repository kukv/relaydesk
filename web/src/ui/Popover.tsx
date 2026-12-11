import * as RadixPopover from "@radix-ui/react-popover";
import type { ReactNode } from "react";

type Props = {
  // ボタンの部品を 1 つ渡す(Radix が開閉の属性を付ける)
  trigger?: ReactNode;
  // trigger の代わりに、位置だけを決める要素を 1 つ渡す(入力欄の caret の位置に出す候補など)。
  // このときは開閉でフォーカスを動かさない(入力欄で打ち続けられるように)
  anchor?: ReactNode;
  // 浮いた枠(role="dialog")の名前。読み上げで何の枠か分かるように必須にする
  label: string;
  children: ReactNode;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
};

// 選択リスト(Picker)などを浮かせて出す枠
export function Popover({ trigger, anchor, label, children, open, onOpenChange }: Props) {
  const keepFocus = anchor !== undefined;
  return (
    <RadixPopover.Root open={open} onOpenChange={onOpenChange}>
      {trigger !== undefined && <RadixPopover.Trigger asChild>{trigger}</RadixPopover.Trigger>}
      {anchor !== undefined && <RadixPopover.Anchor asChild>{anchor}</RadixPopover.Anchor>}
      <RadixPopover.Portal>
        <RadixPopover.Content
          aria-label={label}
          align="start"
          sideOffset={4}
          onOpenAutoFocus={keepFocus ? (e) => e.preventDefault() : undefined}
          onCloseAutoFocus={keepFocus ? (e) => e.preventDefault() : undefined}
          className="z-50 w-60 rounded-card border border-line bg-surface p-1 text-ui text-ink shadow-menu outline-none"
        >
          {children}
        </RadixPopover.Content>
      </RadixPopover.Portal>
    </RadixPopover.Root>
  );
}
