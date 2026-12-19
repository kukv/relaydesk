import { type InputHTMLAttributes, useId, useState } from "react";
import { cx } from "./cx";
import { FieldFrame } from "./field";

type Props = Omit<InputHTMLAttributes<HTMLInputElement>, "type"> & {
  label: string;
  error?: string;
  hint?: string;
};

// ファイルを 1 つ選ぶ欄: 「ファイルを選ぶ」と選んだファイルの名前。ブラウザの欄の文言は言語で変わるので、
// 欄は読み上げとキーボードのために残して見えなくし、押す所は欄を指すラベル(secondary のボタンの見た目)にする。
// ラベルが 2 つあると名前が「<欄の名前> ファイルを選ぶ」になるので、欄の名前は aria-labelledby で欄の名前だけにする
export function FileField({ label, error, hint, className, id, disabled, onChange, ...rest }: Props) {
  const autoId = useId();
  const inputId = id ?? autoId;
  const noteId = `${inputId}-note`;
  const nameId = `${inputId}-name`;
  const labelId = `${inputId}-label`;
  const note = error ?? hint;
  const [fileName, setFileName] = useState<string>();
  return (
    <FieldFrame label={label} htmlFor={inputId} labelId={labelId} noteId={noteId} error={error} hint={hint}>
      <div className={cx("flex min-w-0 items-center gap-2", className)}>
        <input
          {...rest}
          type="file"
          id={inputId}
          disabled={disabled}
          onChange={(e) => {
            setFileName(e.target.files?.[0]?.name);
            onChange?.(e);
          }}
          aria-labelledby={labelId}
          aria-invalid={error ? true : undefined}
          aria-describedby={note ? `${nameId} ${noteId}` : nameId}
          className="peer sr-only"
        />
        <label
          htmlFor={inputId}
          className={cx(
            "inline-flex h-8 shrink-0 items-center rounded-control border border-line bg-surface px-3 text-ui whitespace-nowrap text-ink",
            "peer-focus-visible:outline-2 peer-focus-visible:outline-offset-2 peer-focus-visible:outline-accent",
            disabled ? "cursor-not-allowed text-ink-sub" : "cursor-pointer hover:border-ink/20 hover:bg-ground",
          )}
        >
          ファイルを選ぶ
        </label>
        <span id={nameId} className="min-w-0 truncate text-ui text-ink-sub">
          {fileName ?? "選ばれていません"}
        </span>
      </div>
    </FieldFrame>
  );
}
