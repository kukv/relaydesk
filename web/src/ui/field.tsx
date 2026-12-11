import type { ReactNode } from "react";
import { cx } from "./cx";

// TextField・TextArea・Select が共有する入力欄の枠(見本 5 節「入力欄・セレクト」)
export function fieldClass(invalid: boolean): string {
  return cx(
    "w-full rounded-control border bg-surface text-ink placeholder:text-ink-sub focus:outline-none focus-visible:ring-3 disabled:cursor-not-allowed disabled:text-ink-sub",
    invalid
      ? "border-danger focus-visible:ring-danger/20"
      : "border-line focus-visible:border-accent focus-visible:ring-accent/20",
  );
}

export function FieldFrame({
  label,
  htmlFor,
  noteId,
  error,
  hint,
  children,
}: {
  label: string;
  htmlFor: string;
  noteId: string;
  error?: string;
  hint?: string;
  children: ReactNode;
}) {
  const note = error ?? hint;
  return (
    <div className="flex flex-col gap-1">
      <label htmlFor={htmlFor} className="text-xs font-medium text-ink">
        {label}
      </label>
      {children}
      {note && (
        <p id={noteId} className={cx("m-0 text-xs", error ? "text-danger-ink" : "text-ink-sub")}>
          {note}
        </p>
      )}
    </div>
  );
}
