import type { ReactNode } from "react";
import { cx } from "./cx";

type Props = {
  // 名前の前の印(分類のアイコン・色の点)。見出しの名前と重ねて読まないよう読み上げない
  icon?: ReactNode;
  label: string;
  count: number;
  // bar: 表の枠の上の帯(リストの広い画面)。plain: 地の上にそのまま置く(スマホのリスト・ボードの列)
  variant?: "plain" | "bar";
};

// グループ・列の見出し(印 + 名前 + 件数)。リストのグループとボードの列で使う
export function GroupHeading({ icon, label, count, variant = "plain" }: Props) {
  return (
    <h2
      className={cx(
        "m-0 flex items-center gap-2 text-xs font-semibold",
        variant === "bar" ? "border-b border-line bg-ground px-3 py-2" : "px-1",
      )}
    >
      <span aria-hidden="true" className="flex">
        {icon}
      </span>
      {label}
      <span className="font-normal text-ink-sub tabular-nums">{count}</span>
    </h2>
  );
}
