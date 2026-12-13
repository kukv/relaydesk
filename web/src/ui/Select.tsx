import * as Radix from "@radix-ui/react-select";
import { Check, ChevronDown } from "lucide-react";
import { type ReactNode, useId } from "react";
import { cx } from "./cx";
import { fieldClass, FieldFrame } from "./field";

// text: label が ReactNode のとき、title(全文)に出す文字。label が文字列なら省略してよい
export type SelectOption = { value: string; label: ReactNode; text?: string; disabled?: boolean };

function titleOf(o: SelectOption | undefined): string | undefined {
  return o?.text ?? (typeof o?.label === "string" ? o.label : undefined);
}

type Props = {
  label: string;
  value: string | undefined;
  onValueChange: (value: string) => void;
  options: SelectOption[];
  placeholder?: string;
  error?: string;
  hint?: string;
  disabled?: boolean;
  // 名前を隣に別の形で出しているとき(行の見出しなど)は、読み上げだけに残す
  hideLabel?: boolean;
  // 欄の外にある説明の要素の id(複数の欄で 1 つの説明を共有するとき)。hint・error と並べて読み上げる
  describedBy?: string;
};

export function Select({
  label,
  value,
  onValueChange,
  options,
  placeholder,
  error,
  hint,
  disabled,
  hideLabel,
  describedBy,
}: Props) {
  const id = useId();
  const noteId = `${id}-note`;
  const note = error ?? hint;
  const selectedTitle = titleOf(options.find((o) => o.value === value));
  return (
    <FieldFrame label={label} htmlFor={id} noteId={noteId} error={error} hint={hint} hideLabel={hideLabel}>
      {/* undefined を渡すと Radix が自前の状態に切り替わるので、未選択は "" で渡す("" は placeholder を出す) */}
      <Radix.Root value={value ?? ""} onValueChange={onValueChange} disabled={disabled}>
        <Radix.Trigger
          id={id}
          aria-invalid={error ? true : undefined}
          aria-describedby={[note ? noteId : undefined, describedBy].filter(Boolean).join(" ") || undefined}
          className={cx(
            fieldClass(!!error),
            "flex h-8 items-center justify-between gap-2 px-2.5 text-left data-[placeholder]:text-ink-sub",
          )}
        >
          {/* 長い選択肢は 1 行で省略し、全文は title で見せる */}
          <span className="min-w-0 truncate" title={selectedTitle}>
            <Radix.Value placeholder={placeholder} />
          </span>
          <Radix.Icon>
            <ChevronDown aria-hidden="true" className="size-3.5 text-ink-sub" strokeWidth={2} />
          </Radix.Icon>
        </Radix.Trigger>
        <Radix.Portal>
          <Radix.Content
            position="popper"
            sideOffset={4}
            className="z-50 max-h-(--radix-select-content-available-height) max-w-(--radix-select-content-available-width) min-w-(--radix-select-trigger-width) overflow-hidden rounded-card border border-line bg-surface p-1 text-ui text-ink shadow-menu"
          >
            <Radix.Viewport>
              {options.map((o) => (
                <Radix.Item
                  key={o.value}
                  value={o.value}
                  disabled={o.disabled}
                  title={titleOf(o)}
                  className="flex h-8 cursor-default items-center gap-2 rounded-control px-2 outline-none select-none data-[disabled]:text-ink-sub data-[highlighted]:bg-ink/6"
                >
                  <span className="min-w-0 flex-1 truncate">
                    <Radix.ItemText>{o.label}</Radix.ItemText>
                  </span>
                  <Radix.ItemIndicator className="ml-auto">
                    <Check aria-hidden="true" className="size-3.5 text-accent" strokeWidth={2.4} />
                  </Radix.ItemIndicator>
                </Radix.Item>
              ))}
            </Radix.Viewport>
          </Radix.Content>
        </Radix.Portal>
      </Radix.Root>
    </FieldFrame>
  );
}
