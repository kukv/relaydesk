import { cx } from "./cx";

// ワークスペースのデータの色(ステータス・ラベル・プロジェクト・選択肢)の点。
// 地に近い色でも形が見えるよう、薄い輪郭(outline)を付ける(§5.2)
export function ColorDot({
  color,
  size = 8,
  className,
}: {
  color: string;
  size?: 8 | 10;
  className?: string;
}) {
  return (
    <span
      aria-hidden="true"
      className={cx(
        "inline-block shrink-0 rounded-full ring-1 ring-outline",
        size === 8 ? "size-2" : "size-2.5",
        className,
      )}
      style={{ backgroundColor: color }}
    />
  );
}
