import { Zap } from "lucide-react";
import { cx } from "./cx";

export type AvatarKind = "user" | "team" | "agent" | "rule";

const sizes = {
  sm: "size-5 text-[10px]",
  md: "size-6 text-2xs",
  lg: "size-8 text-xs",
};

const kinds = {
  // 人 = 丸に頭文字
  user: "rounded-full bg-accent-soft font-semibold text-accent-hover",
  // チーム = 角丸四角(灰色)に頭文字
  team: "rounded-control bg-line font-semibold text-ink",
  // エージェント = 角丸四角に「AI」
  agent: "rounded-control bg-ink text-surface font-bold",
  // 自動化ルール = 角丸四角に稲妻
  rule: "rounded-control bg-accent-soft text-accent-hover",
};

// 名前は隣に文字で出す前提で、アバター自体は読み上げない
export function Avatar({
  kind,
  name,
  size = "md",
  className,
}: {
  kind: AvatarKind;
  name: string;
  size?: "sm" | "md" | "lg";
  className?: string;
}) {
  return (
    <span
      aria-hidden="true"
      title={name}
      className={cx(
        "inline-flex shrink-0 items-center justify-center select-none",
        sizes[size],
        kinds[kind],
        className,
      )}
    >
      {kind === "agent" ? (
        "AI"
      ) : kind === "rule" ? (
        <Zap className="size-[60%]" strokeWidth={2.2} />
      ) : (
        ([...name.trim()][0] ?? "")
      )}
    </span>
  );
}
