import { Avatar, type AvatarKind } from "./Avatar";
import { cx } from "./cx";

type Item = { kind: AvatarKind; name: string };

// 重ねたアバター。max を超えた分は +N にまとめ、全員の名前を読み上げ用の名前にする
export function AvatarStack({ items, max }: { items: Item[]; max: number }) {
  const shown = items.slice(0, max);
  const rest = items.length - shown.length;
  const ring = "ring-2 ring-surface";
  return (
    <span role="img" aria-label={items.map((i) => i.name).join("、")} className="inline-flex items-center">
      {shown.map((item, i) => (
        <Avatar key={i} kind={item.kind} name={item.name} className={cx(ring, i > 0 && "-ml-1.5")} />
      ))}
      {rest > 0 && (
        <span
          aria-hidden="true"
          className={cx(
            "-ml-1.5 inline-flex size-6 items-center justify-center rounded-full bg-line text-[10px] font-semibold text-ink tabular-nums",
            ring,
          )}
        >
          +{rest}
        </span>
      )}
    </span>
  );
}
