import * as RadixDialog from "@radix-ui/react-dialog";
import { X } from "lucide-react";
import type { ReactNode } from "react";
import { IconButton } from "./IconButton";
import { useRestoreFocus } from "./useRestoreFocus";

type Props = {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  children: ReactNode;
  footer?: ReactNode;
};

// 見本 5 節「ダイアログ(タスク作成)」: 見出しと閉じる / 中身 / 右寄せの操作
export function Dialog({ open, onOpenChange, title, children, footer }: Props) {
  const restoreFocus = useRestoreFocus();
  return (
    <RadixDialog.Root open={open} onOpenChange={onOpenChange}>
      <RadixDialog.Portal>
        <RadixDialog.Overlay className="fixed inset-0 z-40 bg-scrim" />
        <RadixDialog.Content
          aria-describedby={undefined}
          {...restoreFocus}
          tabIndex={-1}
          className="fixed top-1/2 left-1/2 z-50 flex max-h-[85vh] w-[calc(100%-2rem)] max-w-lg -translate-x-1/2 -translate-y-1/2 flex-col rounded-card border border-line bg-surface text-ui text-ink shadow-overlay outline-none"
        >
          <div className="flex items-center gap-2 border-b border-line-soft px-3.5 py-3">
            <RadixDialog.Title className="m-0 flex-1 text-ui font-semibold">{title}</RadixDialog.Title>
            <RadixDialog.Close asChild>
              <IconButton
                size="sm"
                label="閉じる"
                icon={<X aria-hidden="true" className="size-3.5" strokeWidth={2} />}
              />
            </RadixDialog.Close>
          </div>
          <div className="flex-1 overflow-y-auto px-3.5 py-3">{children}</div>
          {footer && (
            <div className="flex justify-end gap-2 border-t border-line-soft px-3.5 py-2.5">{footer}</div>
          )}
        </RadixDialog.Content>
      </RadixDialog.Portal>
    </RadixDialog.Root>
  );
}
