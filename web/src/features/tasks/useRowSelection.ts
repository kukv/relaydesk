import { useEffect, useState } from "react";
import { useShortcut } from "../../app/shortcuts";

/**
 * 表の行のキーボード操作(リスト・マイタスク): J・K で行を選び、Enter で開き、Esc で選択を外す。
 * 選択は表示中の行の通し番号で持つ(行に `data-row-index` を付けると、選んだ行が見える位置へ動く)。
 * enabled が偽(スマホの幅・行が無い)の間は J・K・Enter を効かせない。
 */
export function useRowSelection(
  count: number,
  enabled: boolean,
  onOpen: (index: number) => void,
): { current: number | null; select: (index: number) => void } {
  const [selected, setSelected] = useState<number | null>(null);
  const current = selected !== null && selected < count ? selected : null;

  useEffect(() => {
    if (current === null) return;
    document.querySelector(`[data-row-index="${current}"]`)?.scrollIntoView?.({ block: "nearest" });
  }, [current]);

  const keyboard = enabled && count > 0;
  useShortcut("j", () => {
    if (keyboard) setSelected(current === null ? 0 : Math.min(current + 1, count - 1));
  });
  useShortcut("k", () => {
    if (keyboard) setSelected(current === null ? 0 : Math.max(current - 1, 0));
  });
  useShortcut("Enter", (e) => {
    // ボタン・リンクの上の Enter はそれ自身の操作に任せる
    if (e.target instanceof Element && e.target.closest("a, button")) return;
    if (keyboard && current !== null) onOpen(current);
  });
  useShortcut("Escape", () => setSelected(null));

  return { current, select: setSelected };
}
