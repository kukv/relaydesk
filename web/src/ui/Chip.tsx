import { X } from "lucide-react";
import type { ReactNode } from "react";
import { cx } from "./cx";

type Props = {
  tone?: "neutral" | "accent";
  onRemove?: () => void;
  // onRemove のボタンの名前。省くと children が文字列なら「<children> を外す」
  removeLabel?: string;
  children: ReactNode;
  className?: string;
};

// 色の点 + 名前のステータス、絞り込みの条件などを出す小さな札。accent は選択中(絞り込み)
export function Chip({ tone = "neutral", onRemove, removeLabel, children, className }: Props) {
  const label = removeLabel ?? (typeof children === "string" ? `${children} を外す` : "外す");
  return (
    <span
      className={cx(
        "inline-flex h-[22px] items-center gap-1.5 rounded-chip border px-2 text-xs",
        tone === "accent"
          ? "border-accent/30 bg-accent-soft text-accent-hover"
          : "border-line bg-surface text-ink",
        onRemove && "pr-0.5",
        className,
      )}
    >
      {children}
      {onRemove && (
        <button
          type="button"
          aria-label={label}
          onClick={onRemove}
          className="inline-flex size-4 items-center justify-center rounded-chip hover:bg-ink/8 focus-visible:outline-2 focus-visible:outline-accent"
        >
          <X aria-hidden="true" className="size-3" strokeWidth={2} />
        </button>
      )}
    </span>
  );
}
