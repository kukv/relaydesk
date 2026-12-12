import type { ComponentProps, ReactNode } from "react";
import { cx } from "./cx";

// ボード(見本 A-board)の部品。ドラッグの振る舞いは持たず、画面が ref と props を渡す

type ColumnProps = {
  // 列の名前(region の名前)
  label: string;
  // 見出し(GroupHeading)
  heading: ReactNode;
  children?: ReactNode;
};

/** ボードの列。灰色の地の縦の枠で、見出しの下にカードを積む。 */
export function BoardColumn({ label, heading, children }: ColumnProps) {
  return (
    <section aria-label={label} className="flex w-60 shrink-0 flex-col gap-2 rounded-card bg-side p-2">
      {heading}
      {children}
    </section>
  );
}

type CardProps = ComponentProps<"a"> & {
  // lifted: ドラッグ中に指に付いてくるカード(影とアクセントの枠)。placeholder: ドラッグ中の元の位置(点線の枠で中身は隠す)
  variant?: "default" | "lifted" | "placeholder";
};

/** ボードのカードの枠(タスクの詳細へのリンク)。ブラウザ標準のリンクのドラッグは止める。 */
export function BoardCard({ variant = "default", className, ...rest }: CardProps) {
  return (
    <a
      draggable={false}
      {...rest}
      className={cx(
        "flex flex-col gap-2 rounded-control border bg-surface p-2.5 text-ink no-underline select-none",
        variant === "default" &&
          "border-line hover:border-ink/20 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-accent",
        variant === "lifted" && "cursor-grabbing border-accent shadow-overlay",
        variant === "placeholder" && "border-dashed border-accent/40 bg-accent-soft *:invisible",
        className,
      )}
    />
  );
}

/** 落とし先の挿入線(カードが入る位置)。 */
export function BoardInsertLine() {
  return (
    <div aria-hidden="true" className="relative mx-0.5 h-0.5 shrink-0 rounded-full bg-accent">
      <span className="absolute -top-0.75 -left-0.75 size-2 rounded-full bg-accent" />
    </div>
  );
}
