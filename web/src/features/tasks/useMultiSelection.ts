import { useCallback, useMemo, useState } from "react";

/**
 * 一覧の複数選択。選んだ ID は内部の Set で持ち、返す selectedIds は表示中の行(重複なし・表示の順)との共通部分にする。
 * 絞り込みなどで見えなくなった行は Set からも外す。
 */
export function useMultiSelection(visibleIds: string[]): {
  selectedIds: string[];
  isSelected: (id: string) => boolean;
  toggle: (id: string) => void;
  setMany: (ids: string[], on: boolean) => void;
  clear: () => void;
} {
  const [selected, setSelected] = useState<Set<string>>(() => new Set());

  // visibleIds は毎回新しい配列になり得るので、中身で比べる
  const visibleKey = visibleIds.join("\u0000");
  // 見えなくなった ID は選択から外す(また見えても戻さない)。描画中に state を直す
  const [prevKey, setPrevKey] = useState(visibleKey);
  if (prevKey !== visibleKey) {
    setPrevKey(visibleKey);
    const visible = new Set(visibleIds);
    const kept = [...selected].filter((id) => visible.has(id));
    if (kept.length !== selected.size) setSelected(new Set(kept));
  }
  const selectedIds = useMemo(
    () => [...new Set(visibleKey === "" ? [] : visibleKey.split("\u0000"))].filter((id) => selected.has(id)),
    [visibleKey, selected],
  );

  const isSelected = useCallback((id: string) => selected.has(id), [selected]);

  const toggle = useCallback((id: string) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (!next.delete(id)) next.add(id);
      return next;
    });
  }, []);

  const setMany = useCallback((ids: string[], on: boolean) => {
    setSelected((prev) => {
      const next = new Set(prev);
      for (const id of ids) {
        if (on) next.add(id);
        else next.delete(id);
      }
      return next;
    });
  }, []);

  const clear = useCallback(() => setSelected(new Set()), []);

  return { selectedIds, isSelected, toggle, setMany, clear };
}
