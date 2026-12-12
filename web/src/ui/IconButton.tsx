import type { ButtonHTMLAttributes, ReactNode } from "react";
import { cx } from "./cx";

type Props = Omit<ButtonHTMLAttributes<HTMLButtonElement>, "children"> & {
  label: string;
  icon: ReactNode;
  // md(32px)は枠付き、sm(26px)は枠なし(見本 5 節の「その他の操作」と「閉じる」)。
  // fab(52px)はスマホの画面の右下に浮かせる主の操作(見本 A-mobile の「新規タスク」)。位置は画面が className で決める
  size?: "sm" | "md" | "fab";
};

const sizes = {
  sm: "size-[26px] rounded-control text-ink-sub hover:bg-ink/8 hover:text-ink",
  md: "size-8 rounded-control border border-line bg-surface text-ink-sub hover:border-ink/20 hover:bg-ground hover:text-ink",
  fab: "size-13 rounded-card bg-accent text-on-accent shadow-overlay hover:bg-accent-hover",
};

export function IconButton({
  label,
  icon,
  size = "md",
  type = "button",
  className,
  ...rest
}: Props) {
  return (
    <button
      {...rest}
      type={type}
      aria-label={label}
      className={cx(
        "inline-flex shrink-0 items-center justify-center disabled:cursor-not-allowed disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent",
        sizes[size],
        className,
      )}
    >
      {icon}
    </button>
  );
}
