import { ColorDot } from "./ColorDot";

// ラベルの札(§6「ラベル(灰色の地)」)。ラベルの色はデータの色なので点にだけ使い、字は本文色
export function LabelChip({ name, color }: { name: string; color: string }) {
  return (
    <span className="inline-flex shrink-0 items-center gap-1 rounded-chip bg-ink/6 px-1.5 text-2xs text-ink">
      <ColorDot color={color} />
      {name}
    </span>
  );
}
