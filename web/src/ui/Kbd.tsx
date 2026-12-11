import type { ReactNode } from "react";
import { cx } from "./cx";

export function Kbd({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <kbd
      className={cx(
        "inline-block min-w-[18px] rounded-chip border border-b-2 border-line bg-surface px-1 text-center font-sans text-2xs text-ink-sub",
        className,
      )}
    >
      {children}
    </kbd>
  );
}
