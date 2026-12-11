import { X } from "lucide-react";
import type { ButtonHTMLAttributes, ReactNode } from "react";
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

// 未設定の絞り込みチップ(点線枠、§5)。「+ 絞り込み」のように条件を足す入口に使う。
// Popover・Menu の trigger に渡せるよう、受けた属性をそのまま button に付ける
export function ChipButton({ className, children, ...rest }: ButtonHTMLAttributes<HTMLButtonElement>) {
  return (
    <button
      type="button"
      {...rest}
      className={cx(
        "inline-flex h-[26px] items-center gap-1 rounded-control border border-dashed border-ink/20 px-2 text-xs text-ink-sub hover:text-ink focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent",
        className,
      )}
    >
      {children}
    </button>
  );
}

// 本文・コメントのメンション(@名前)。名前は呼ぶ側がメンバー・チームから引いて渡す
export function MentionChip({ name }: { name: string }) {
  return <span className="rounded-chip bg-accent-soft px-1 font-medium text-accent-hover">@{name}</span>;
}
