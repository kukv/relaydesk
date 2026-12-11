import type { ReactNode } from "react";
import { cx } from "./cx";

// onAccent: primary ボタン(アクセントの地)の上に置く形。見本の「新規タスク C」
export function Kbd({
  children,
  className,
  tone = "default",
}: {
  children: ReactNode;
  className?: string;
  tone?: "default" | "onAccent";
}) {
  return (
    <kbd
      className={cx(
        "inline-block min-w-[18px] rounded-chip px-1 text-center font-sans text-2xs",
        tone === "onAccent"
          ? "bg-on-accent/20 font-medium text-on-accent"
          : "border border-b-2 border-line bg-surface text-ink-sub",
        className,
      )}
    >
      {children}
    </kbd>
  );
}
