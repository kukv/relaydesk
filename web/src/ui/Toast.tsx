import * as RadixToast from "@radix-ui/react-toast";

export type ToastProps = {
  message: string | null;
  action?: { label: string; onAction: () => void };
  onClose: () => void;
};

// 画面の下に出す通知(見本 5 節「トースト」)。ink の地に surface の字で反転させる。
// 840px 未満は下部メニュー(高さ 68px)の上に出す
export function Toast({ message, action, onClose }: ToastProps) {
  return (
    <RadixToast.Provider label="お知らせ" duration={6000} swipeDirection="down">
      <RadixToast.Root
        open={message !== null}
        onOpenChange={(next) => !next && onClose()}
        className="flex w-full max-w-[360px] items-center gap-2.5 rounded-card bg-ink px-3 py-2.5 text-ui text-surface shadow-overlay"
      >
        <RadixToast.Description className="flex-1">{message}</RadixToast.Description>
        {action && (
          <RadixToast.Action
            altText={action.label}
            onClick={action.onAction}
            className="shrink-0 rounded-chip text-xs font-semibold text-inverse-accent hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-inverse-accent"
          >
            {action.label}
          </RadixToast.Action>
        )}
      </RadixToast.Root>
      <RadixToast.Viewport
        label="お知らせ ({hotkey})"
        className="fixed inset-x-0 bottom-[84px] z-60 min-[840px]:bottom-4 m-0 flex list-none flex-col items-center p-0 px-4 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent"
      />
    </RadixToast.Provider>
  );
}
