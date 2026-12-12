import { type Ref, type TextareaHTMLAttributes, useId } from "react";
import { cx } from "./cx";
import { fieldClass, FieldFrame } from "./field";

type Props = TextareaHTMLAttributes<HTMLTextAreaElement> & {
  label: string;
  error?: string;
  hint?: string;
  hideLabel?: boolean;
  ref?: Ref<HTMLTextAreaElement>;
};

export function TextArea({ label, error, hint, hideLabel, className, id, rows = 4, ref, ...rest }: Props) {
  const autoId = useId();
  const inputId = id ?? autoId;
  const noteId = `${inputId}-note`;
  const note = error ?? hint;
  return (
    <FieldFrame label={label} htmlFor={inputId} noteId={noteId} error={error} hint={hint} hideLabel={hideLabel}>
      <textarea
        {...rest}
        ref={ref}
        id={inputId}
        rows={rows}
        aria-invalid={error ? true : undefined}
        aria-describedby={note ? noteId : undefined}
        className={cx(fieldClass(!!error), "px-2.5 py-1.5 text-sm", className)}
      />
    </FieldFrame>
  );
}
