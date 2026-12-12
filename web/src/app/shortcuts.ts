import { useEffect, useRef } from "react";

// 入力欄・contenteditable の中か。jsdom は isContentEditable を持たないので属性で見る
export function isTypingTarget(el: EventTarget | null): boolean {
  if (!(el instanceof Element)) return false;
  if (el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement || el instanceof HTMLSelectElement) {
    return true;
  }
  return el.closest('[contenteditable]:not([contenteditable="false"])') !== null;
}

// Radix のダイアログ(Popover を含む)・メニュー・Select の内容(listbox)が開いているか
export function isOverlayOpen(): boolean {
  return (
    document.querySelector(
      '[data-state="open"][role="dialog"], [data-state="open"][role="menu"], [data-state="open"][role="listbox"]',
    ) !== null
  );
}

// 1 文字のショートカットを登録する(英字は小文字で渡す)。IME の変換中はどのキーも効かせない。
// 入力欄の中とダイアログ・メニューが開いている間は Escape だけを効かせる(入力欄の中で Escape 以外も効かせるなら allowInInput)。
// 先に処理されたイベント(Radix が Esc でダイアログを閉じた等。defaultPrevented)では呼ばない
export function useShortcut(
  key: string,
  handler: (e: KeyboardEvent) => void,
  opts?: { allowInInput?: boolean },
): void {
  const handlerRef = useRef(handler);
  useEffect(() => {
    handlerRef.current = handler;
  });
  const allowInInput = opts?.allowInInput ?? false;

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      // Safari は変換確定の Enter で isComposing が偽になり keyCode 229 を返す
      if (e.isComposing || e.keyCode === 229) return;
      if (e.defaultPrevented) return;
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      // 英字は Caps Lock・Shift で大文字になっても効かせる(1 文字のキーだけ小文字にそろえる。Enter などはそのまま)
      if ((e.key.length === 1 ? e.key.toLowerCase() : e.key) !== key) return;
      if (key === "Escape") {
        handlerRef.current(e);
        return;
      }
      if (!allowInInput && isTypingTarget(e.target)) return;
      if (isOverlayOpen()) return;
      handlerRef.current(e);
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [key, allowInInput]);
}
