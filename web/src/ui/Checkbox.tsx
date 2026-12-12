import * as Radix from "@radix-ui/react-checkbox";
import { Check, Minus } from "lucide-react";
import { useId } from "react";
import { cx } from "./cx";

type Props = {
  // "indeterminate" は一部だけ選ばれている状態(押すと true になる)
  checked: boolean | "indeterminate";
  onCheckedChange: (checked: boolean) => void;
  label: string;
  disabled?: boolean;
  // 名前を隣に別の形で出しているときは、読み上げだけに残す
  hideLabel?: boolean;
  className?: string;
};

export function Checkbox({ checked, onCheckedChange, label, disabled, hideLabel = false, className }: Props) {
  const id = useId();
  return (
    <label
      htmlFor={id}
      className={cx(
        "inline-flex items-center gap-2 text-ui",
        disabled ? "cursor-not-allowed text-ink-sub" : "cursor-pointer text-ink",
        className,
      )}
    >
      <Radix.Root
        id={id}
        checked={checked}
        onCheckedChange={(v) => onCheckedChange(v === true)}
        disabled={disabled}
        className="flex size-4 shrink-0 items-center justify-center rounded-chip border border-ink-sub bg-surface data-[state=checked]:border-accent data-[state=checked]:bg-accent data-[state=indeterminate]:border-accent data-[state=indeterminate]:bg-accent disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent"
      >
        <Radix.Indicator>
          {checked === "indeterminate" ? (
            <Minus aria-hidden="true" className="size-3 text-on-accent" strokeWidth={3} />
          ) : (
            <Check aria-hidden="true" className="size-3 text-on-accent" strokeWidth={3} />
          )}
        </Radix.Indicator>
      </Radix.Root>
      <span className={cx(hideLabel && "sr-only")}>{label}</span>
    </label>
  );
}
