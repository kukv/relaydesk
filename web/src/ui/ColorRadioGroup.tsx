import { useId } from "react";
import { cx } from "./cx";

export type ColorChoice = { value: string; name: string };

type Props = {
  // 何の色かの名前(role="radiogroup" の名前)
  label: string;
  choices: ColorChoice[];
  value: string;
  onChange: (value: string) => void;
};

// 色の見本を並べた単一選択(本物の radio なので ← → で動かせる)。色はワークスペースのデータの色なので style で塗る
export function ColorRadioGroup({ label, choices, value, onChange }: Props) {
  const name = useId();
  return (
    <div role="radiogroup" aria-label={label} className="flex flex-wrap items-center gap-1.5">
      {choices.map((c) => (
        <label key={c.value} title={c.name} className="relative inline-flex cursor-pointer">
          <input
            type="radio"
            name={name}
            value={c.value}
            checked={c.value.toLowerCase() === value.toLowerCase()}
            onChange={() => onChange(c.value)}
            aria-label={c.name}
            className="peer sr-only"
          />
          <span
            aria-hidden="true"
            className={cx(
              "size-5 rounded-full ring-1 ring-outline",
              "peer-checked:ring-2 peer-checked:ring-ink peer-checked:ring-offset-2 peer-checked:ring-offset-surface",
              "peer-focus-visible:outline-2 peer-focus-visible:outline-offset-4 peer-focus-visible:outline-accent",
            )}
            style={{ backgroundColor: c.value }}
          />
        </label>
      ))}
    </div>
  );
}
