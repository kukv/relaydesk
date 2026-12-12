import * as ToggleGroup from "@radix-ui/react-toggle-group";
import { cx } from "./cx";

type Props = {
  // 何を切り替えるかの名前(role="radiogroup" の名前)。読み上げで分かるように必須にする
  label: string;
  items: { value: string; label: string }[];
  value: string;
  onChange: (value: string) => void;
};

// 見本 5 節「表示切り替え」: 灰色の溝の中で選択が白く浮く
export function SegmentedControl({ label, items, value, onChange }: Props) {
  return (
    <ToggleGroup.Root
      type="single"
      aria-label={label}
      value={value}
      // 選択中をもう一度押すと Radix は "" を渡す。選択を外させない
      onValueChange={(v) => v && onChange(v)}
      className="inline-flex gap-0.5 rounded-control bg-ink/8 p-0.5 text-ui"
    >
      {items.map((item) => (
        <ToggleGroup.Item
          key={item.value}
          value={item.value}
          className={cx(
            "rounded-chip px-2.5 py-1 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent",
            item.value === value ? "bg-surface font-medium text-ink shadow-xs" : "text-ink-sub hover:text-ink",
          )}
        >
          {item.label}
        </ToggleGroup.Item>
      ))}
    </ToggleGroup.Root>
  );
}
