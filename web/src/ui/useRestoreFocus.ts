import { useRef } from "react";

// メニューの項目は選ぶと外れて戻り先にならないので、そのメニューを開いたボタンを返す(メニューの外なら null)
function menuTrigger(el: HTMLElement | null) {
  const labelledBy = el?.closest('[role="menu"]')?.getAttribute("aria-labelledby");
  return labelledBy ? document.getElementById(labelledBy) : null;
}

// Radix Dialog は Trigger を使わない制御モードだと閉じたときにフォーカスを戻さない。
// 開く直前にフォーカスしていた要素を覚えておき、閉じたら戻す。
export function useRestoreFocus() {
  const previous = useRef<HTMLElement | null>(null);
  return {
    onOpenAutoFocus: (event: Event) => {
      const active = document.activeElement instanceof HTMLElement ? document.activeElement : null;
      previous.current = menuTrigger(active) ?? active;
      // 開いた直後は最初のボタンでなく dialog 自体にフォーカスし、リングは Tab を押してから出す
      event.preventDefault();
      if (event.target instanceof HTMLElement) {
        // data-autofocus の入力欄があればそこへ、無ければ dialog 自体へ
        const target = event.target.querySelector<HTMLElement>("[data-autofocus]") ?? event.target;
        target.focus();
      }
    },
    onCloseAutoFocus: (event: Event) => {
      event.preventDefault();
      previous.current?.focus();
    },
  };
}
