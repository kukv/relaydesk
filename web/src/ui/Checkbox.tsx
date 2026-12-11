import * as Radix from "@radix-ui/react-checkbox";
import { Check } from "lucide-react";
import { useId } from "react";
import { cx } from "./cx";

type Props = {
  checked: boolean;
  onCheckedChange: (checked: boolean) => void;
  label: string;
  disabled?: boolean;
  className?: string;
};

export function Checkbox({ checked, onCheckedChange, label, disabled, className }: Props) {
  const id = useId();
  return (
    <label
      htmlFor={id}
      className={cx(
        "inline-flex items-center gap-2 text-ui text-ink",
        disabled ? "cursor-not-allowed text-ink-sub" : "cursor-pointer",
        className,
      )}
    >
      <Radix.Root
        id={id}
        checked={checked}
        onCheckedChange={(v) => onCheckedChange(v === true)}
        disabled={disabled}
        className="flex size-4 shrink-0 items-center justify-center rounded-chip border border-ink-sub bg-surface data-[state=checked]:border-accent data-[state=checked]:bg-accent disabled:opacity-50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent"
      >
        <Radix.Indicator>
          <Check aria-hidden="true" className="size-3 text-on-accent" strokeWidth={3} />
        </Radix.Indicator>
      </Radix.Root>
      {label}
    </label>
  );
}
