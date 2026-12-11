import type { ReactNode } from "react";
import { cx } from "./cx";

// 未読数などの件数のバッジ。accent は目立たせる数(未読)、neutral はただの件数
export function Badge({
  tone = "accent",
  children,
  className,
}: {
  tone?: "accent" | "neutral";
  children: ReactNode;
  className?: string;
}) {
  return (
    <span
      className={cx(
        "inline-flex h-[18px] min-w-[18px] items-center justify-center rounded-full px-1.5 text-2xs font-semibold tabular-nums",
        tone === "accent" ? "bg-accent text-on-accent" : "bg-line text-ink",
        className,
      )}
    >
      {children}
    </span>
  );
}
