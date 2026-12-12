import { ColorRadioGroup, type ColorChoice } from "../../ui/ColorRadioGroup";

/** ステータス・ラベル・プロジェクト・選択肢の色の選択肢(16 色)。 */
export const COLOR_CHOICES: ColorChoice[] = [
  { value: "#64748B", name: "スレート" },
  { value: "#94A3B8", name: "薄いスレート" },
  { value: "#9CA3AF", name: "グレー" },
  { value: "#2563EB", name: "青" },
  { value: "#4F46E5", name: "藍" },
  { value: "#0284C7", name: "空" },
  { value: "#0891B2", name: "シアン" },
  { value: "#0D9488", name: "ティール" },
  { value: "#16A34A", name: "緑" },
  { value: "#65A30D", name: "ライム" },
  { value: "#CA8A04", name: "黄" },
  { value: "#D97706", name: "オレンジ" },
  { value: "#EA580C", name: "朱" },
  { value: "#DC2626", name: "赤" },
  { value: "#DB2777", name: "ピンク" },
  { value: "#9333EA", name: "紫" },
];

/**
 * 16 色から 1 つ選ぶ。今の色が 16 色に無いとき(過去に別の色で作られたものなど)は、先頭に「今の色」として並べる。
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
