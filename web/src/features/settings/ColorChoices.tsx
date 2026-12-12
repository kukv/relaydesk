import { ColorRadioGroup, type ColorChoice } from "../../ui/ColorRadioGroup";

/** ステータス・ラベル・プロジェクト・選択肢の色の選択肢(計画の 8 色)。 */
export const COLOR_CHOICES: ColorChoice[] = [
  { value: "#64748B", name: "グレー" },
  { value: "#2563EB", name: "青" },
  { value: "#0891B2", name: "シアン" },
  { value: "#16A34A", name: "緑" },
  { value: "#CA8A04", name: "黄" },
  { value: "#D97706", name: "オレンジ" },
  { value: "#DC2626", name: "赤" },
  { value: "#9333EA", name: "紫" },
];

/**
 * 8 色から 1 つ選ぶ。今の色が 8 色に無いとき(既定の Backlog の #94A3B8 など)は、先頭に「今の色」として並べる。
 * サーバは色を小文字で返すので、大文字小文字をそろえて比べる。
 */
export function ColorChoices({
  value,
  onChange,
  label = "色",
}: {
  value: string;
  onChange: (value: string) => void;
  label?: string;
}) {
  const known = COLOR_CHOICES.some((c) => c.value.toLowerCase() === value.toLowerCase());
  const choices = known ? COLOR_CHOICES : [{ value, name: "今の色" }, ...COLOR_CHOICES];
  return <ColorRadioGroup label={label} choices={choices} value={value} onChange={onChange} />;
}
