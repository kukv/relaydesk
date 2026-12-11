import { type InputHTMLAttributes, useId } from "react";
import { cx } from "./cx";
import { fieldClass, FieldFrame } from "./field";

type Props = InputHTMLAttributes<HTMLInputElement> & {
  label: string;
  error?: string;
  hint?: string;
  hideLabel?: boolean;
};

export function TextField({ label, error, hint, hideLabel, className, id, ...rest }: Props) {
  const autoId = useId();
  const inputId = id ?? autoId;
  const noteId = `${inputId}-note`;
  const note = error ?? hint;
  return (
    <FieldFrame label={label} htmlFor={inputId} noteId={noteId} error={error} hint={hint} hideLabel={hideLabel}>
      <input
        {...rest}
        id={inputId}
        aria-invalid={error ? true : undefined}
        aria-describedby={note ? noteId : undefined}
        className={cx(fieldClass(!!error), "h-8 px-2.5", className)}
      />
    </FieldFrame>
  );
}
