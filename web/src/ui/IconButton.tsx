import type { ButtonHTMLAttributes, ReactNode } from "react";
import { cx } from "./cx";

type Props = Omit<ButtonHTMLAttributes<HTMLButtonElement>, "children"> & {
  label: string;
  icon: ReactNode;
  // md(32px)は枠付き、sm(26px)は枠なし(見本 5 節の「その他の操作」と「閉じる」)
  size?: "sm" | "md";
};

const sizes = {
  sm: "size-[26px] hover:bg-ink/8",
  md: "size-8 border border-line bg-surface hover:border-ink/20 hover:bg-ground",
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
        "inline-flex shrink-0 items-center justify-center rounded-control text-ink-sub hover:text-ink disabled:cursor-not-allowed disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent",
        sizes[size],
        className,
      )}
    >
      {icon}
    </button>
  );
}
