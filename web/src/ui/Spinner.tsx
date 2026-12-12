import { Loader2 } from "lucide-react";
import { cx } from "./cx";

type Props = { label?: string; className?: string; decorative?: boolean };

export function Spinner({ label = "読み込み中", className, decorative = false }: Props) {
  const a11y = decorative ? { "aria-hidden": true } : { role: "progressbar", "aria-label": label };
  return (
    <span {...a11y} className={cx("inline-flex", className)}>
      <Loader2 aria-hidden="true" className="size-4 animate-spin" strokeWidth={1.8} />
    </span>
  );
}
