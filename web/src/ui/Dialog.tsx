import * as RadixDialog from "@radix-ui/react-dialog";
import { X } from "lucide-react";
import type { ReactNode } from "react";
import { cx } from "./cx";
import { IconButton } from "./IconButton";
import { useRestoreFocus } from "./useRestoreFocus";

type Props = {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  children: ReactNode;
  footer?: ReactNode;
  // palette: 上に寄せた幅 640px の枠(見本 A-search)。見出しの帯を出さず(title は読み上げだけ)、中身に余白を付けない。
  // 結果の数で高さが変わっても入力欄が動かないよう、真ん中でなく上に置く
  variant?: "default" | "palette";
  // default の幅。wide は広い画面で中身を 2 列に組むとき(スマホは画面の幅に収まる)
  size?: "md" | "wide";
};

// 見本 5 節「ダイアログ(タスク作成)」: 見出しと閉じる / 中身 / 右寄せの操作
export function Dialog({ open, onOpenChange, title, children, footer, variant = "default", size = "md" }: Props) {
  const restoreFocus = useRestoreFocus();
  const palette = variant === "palette";
  return (
    <RadixDialog.Root open={open} onOpenChange={onOpenChange}>
      <RadixDialog.Portal>
        <RadixDialog.Overlay className="fixed inset-0 z-40 bg-scrim" />
        <RadixDialog.Content
          aria-describedby={undefined}
          {...restoreFocus}
          // 並べ替えのつまみを掴んでいる間(dnd-kit が aria-pressed を付ける)の Esc は並べ替えをやめるだけにし、閉じない
          onEscapeKeyDown={(e) => {
            if (e.target instanceof Element && e.target.closest('[aria-roledescription="sortable"][aria-pressed="true"]')) {
              e.preventDefault();
            }
          }}
          tabIndex={-1}
          className={cx(
            "fixed left-1/2 z-50 flex w-[calc(100%-2rem)] -translate-x-1/2 flex-col rounded-card border border-line bg-surface text-ui text-ink shadow-overlay outline-none",
            palette
              ? "top-4 max-h-[calc(100svh-2rem)] max-w-160 overflow-hidden min-[840px]:top-24 min-[840px]:max-h-[calc(100svh-8rem)]"
              : cx("top-1/2 max-h-[85vh] -translate-y-1/2", size === "wide" ? "max-w-3xl" : "max-w-lg"),
          )}
        >
          {palette ? (
            <RadixDialog.Title className="sr-only">{title}</RadixDialog.Title>
          ) : (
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
          )}
          <div className={palette ? "flex min-h-0 flex-1 flex-col" : "flex-1 overflow-y-auto px-3.5 py-3"}>
            {children}
          </div>
          {footer && (
            <div
              className={
                palette
                  ? "flex flex-wrap items-center gap-3.5 border-t border-line bg-ground px-3.5 py-2 text-2xs text-ink-sub"
                  : "flex justify-end gap-2 border-t border-line-soft px-3.5 py-2.5"
              }
            >
              {footer}
            </div>
          )}
        </RadixDialog.Content>
      </RadixDialog.Portal>
    </RadixDialog.Root>
  );
}
