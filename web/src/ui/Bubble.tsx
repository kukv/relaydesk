import type { ReactNode } from "react";
import { cx } from "./cx";

// コメントの吹き出し(見本 A-detail・デザイン §8.5)。左のアバターへ向くしっぽを付ける。
// しっぽは枠と同じ地の四角を 45 度回し、左と下の辺だけに枠線を引く
export function Bubble({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <div
      data-bubble=""
      className={cx(
        "relative flex min-w-0 flex-1 flex-col gap-1 rounded-card border border-line bg-ground px-3.5 py-2.5",
        className,
      )}
    >
      <span
        aria-hidden="true"
        data-bubble-tail=""
        className="absolute top-2.5 -left-1.5 size-2.5 rotate-45 border-b border-l border-line bg-ground"
      />
      {children}
    </div>
  );
}
