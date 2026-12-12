import { X } from "lucide-react";
import type { ReactNode } from "react";
import { IconButton } from "./IconButton";

type Props = {
  count: number;
  onClear: () => void;
  // 操作のボタン
  children: ReactNode;
};

// 一覧で選んだタスクへの操作を、画面の下中央に浮かべる帯。
// トースト(下端から 16px、840px 未満は下部メニューの上 84px)に隠れないよう、その上に置く
export function SelectionBar({ count, onClear, children }: Props) {
  return (
    <div
      role="toolbar"
      aria-label="選択したタスクの操作"
      className="fixed bottom-[148px] min-[840px]:bottom-20 left-1/2 z-30 flex -translate-x-1/2 items-center gap-3 rounded-card border border-line bg-surface px-3 py-2 shadow-menu"
    >
      <span className="text-ui font-semibold text-ink">{count} 件選択中</span>
      <div className="flex items-center gap-2">{children}</div>
      <IconButton size="sm" label="選択を解除" icon={<X aria-hidden="true" className="size-4" />} onClick={onClear} />
    </div>
  );
}
