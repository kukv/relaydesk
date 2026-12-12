import type { ComponentProps, ReactNode } from "react";
import { cx } from "./cx";

// ガント(見本 A-gantt)の部品。位置(left・width の px)は画面が計算して渡し、ドラッグの振る舞いは画面が持つ。
// 左の名前の列は横にスクロールしても残る。名前の列の幅は GanttRow と GanttBody で同じクラスを使う

// スマホは時間軸を広く残すため狭くする。GANTT_NAME_WIDTH(px)はこのクラスと同じ値にそろえる
const NAME_WIDTH = "w-28 min-[840px]:w-60";
const NAME_OFFSET = "left-28 min-[840px]:left-60";

/** 左の名前の列の幅(px)。画面が時間軸に使える幅を出すのに使う。 */
export const GANTT_NAME_WIDTH = { narrow: 112, wide: 240 } as const;

/** ガント全体の枠。横にスクロールする。ref は「今日へ」のスクロールに使う。 */
export function GanttChart({ className, ...rest }: ComponentProps<"div">) {
  return (
    <div
      role="region"
      {...rest}
      className={cx("overflow-x-auto rounded-card border border-line bg-surface", className)}
    />
  );
}

type RowProps = {
  // header: 目盛りの行。group: マイルストーンの行。task: タスクの行
  variant: "header" | "group" | "task";
  // 左の列の中身
  name: ReactNode;
  // 右の時間軸の幅(px)
  width: number;
  children?: ReactNode;
};

/** 1 行(左に名前、右に時間軸)。時間軸の中身は left を px で指定して置く。 */
export function GanttRow({ variant, name, width, children }: RowProps) {
  return (
    <div
      className={cx(
        "flex",
        // 目盛りの行の下の線は、次のマイルストーンの行の上の線が兼ねる
        variant === "header" && "bg-ground text-xs text-ink-sub",
        variant === "group" && "border-t border-line bg-ink/2",
        variant === "task" && "border-t border-line-soft",
      )}
    >
      <div
        className={cx(
          "sticky left-0 z-20 flex shrink-0 items-center border-r border-line px-3",
          NAME_WIDTH,
          variant === "task" ? "h-11 bg-surface min-[840px]:h-7" : "h-8 bg-ground",
        )}
      >
        {name}
      </div>
      <div className="relative shrink-0" style={{ width }}>
        {children}
      </div>
    </div>
  );
}

/** 目盛りの 1 列の見出し。 */
export function GanttScaleLabel({ left, width, children }: { left: number; width: number; children: ReactNode }) {
  return (
    <span
      className="absolute inset-y-0 flex items-center overflow-hidden border-l border-line-soft px-1.5 whitespace-nowrap tabular-nums"
      style={{ left, width }}
    >
      {children}
    </span>
  );
}

type BodyProps = {
  // 目盛りの区切りの線の位置(px)
  lines: number[];
  // 今日の線
  today: { left: number; label: string };
  children: ReactNode;
};

/** 行の並び。後ろに目盛りの線、上に今日の線を重ねる。 */
export function GanttBody({ lines, today, children }: BodyProps) {
  return (
    <div className="relative">
      <div aria-hidden="true" className={cx("pointer-events-none absolute inset-y-0", NAME_OFFSET)}>
        {lines.map((left) => (
          <span key={left} className="absolute inset-y-0 w-px bg-line-soft" style={{ left }} />
        ))}
      </div>
      {children}
      <div className={cx("pointer-events-none absolute inset-y-0 z-10", NAME_OFFSET)}>
        <div
          role="img"
          aria-label={`今日 ${today.label}`}
          className="absolute inset-y-0 w-0 border-l-2 border-danger"
          style={{ left: today.left }}
        >
          <span
            aria-hidden="true"
            className="absolute top-1 left-0 -translate-x-1/2 rounded-chip bg-danger-ink px-1 text-2xs font-semibold text-on-accent tabular-nums"
          >
            {today.label}
          </span>
        </div>
      </div>
    </div>
  );
}

/** 左の列のマイルストーンの名前と期限(見出し)。 */
export function GanttGroupName({ icon, label, detail }: { icon?: ReactNode; label: string; detail?: string }) {
  return (
    <h2 className="m-0 flex min-w-0 flex-1 items-center gap-1.5 text-xs font-semibold">
      {icon && (
        <span aria-hidden="true" className="flex text-ink-sub">
          {icon}
        </span>
      )}
      <span className="flex-1 truncate">{label}</span>
      {detail && <span className="font-normal text-ink-sub tabular-nums">{detail}</span>}
    </h2>
  );
}

/** 左の列のタスク(詳細へのリンク)。 */
export function GanttTaskName({ taskKey, title, ...rest }: ComponentProps<"a"> & { taskKey: string; title: string }) {
  return (
    <a
      {...rest}
      className="flex min-w-0 flex-1 flex-col items-start justify-center self-stretch text-ink no-underline focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-accent min-[840px]:flex-row min-[840px]:items-center min-[840px]:justify-start min-[840px]:gap-2 min-[840px]:pl-4"
    >
      {/* スマホは列が狭いので、キーとタイトルを 2 行に分ける。キーは折り返さない */}
      <span className="shrink-0 text-2xs whitespace-nowrap text-ink-sub tabular-nums">{taskKey}</span>
      <span className="max-w-full truncate">{title}</span>
    </a>
  );
}

type BarProps = ComponentProps<"div"> & {
  left: number;
  width: number;
  // ステータスの色(データの色)。薄めた地と枠に使う
  color: string;
  // ドラッグで動かせる
  draggable?: boolean;
  // ドラッグ中
  dragging?: boolean;
  // バーの中に出す文字(収まらない分は省略記号で切れる)
  label?: string;
};

/** 期間のバー。ステータスの色を薄めた地 + 元の色の枠。 */
export function GanttBar({ left, width, color, draggable = false, dragging = false, label, className, style, ...rest }: BarProps) {
  return (
    <div
      {...rest}
      className={cx(
        "absolute top-1/2 h-5 -translate-y-1/2 overflow-hidden rounded-chip border select-none",
        draggable && "cursor-grab touch-none",
        dragging && "cursor-grabbing shadow-menu",
        className,
      )}
      style={{
        ...style,
        left,
        width,
        borderColor: color,
        backgroundColor: `color-mix(in srgb, ${color} 18%, transparent)`,
      }}
    >
      {label && <span aria-hidden="true" className="pointer-events-none block truncate px-1.5 text-xs leading-[18px] text-ink">{label}</span>}
    </div>
  );
}

/** バーの端のつまみ(開始日・期限を変える)。left はつまみの中心。 */
export function GanttHandle({ left, color, className, style, ...rest }: ComponentProps<"div"> & { left: number; color: string }) {
  return (
    <div
      aria-hidden="true"
      {...rest}
      className={cx(
        "absolute top-1/2 h-3.5 w-1.5 -translate-x-1/2 -translate-y-1/2 cursor-ew-resize touch-none rounded-chip border bg-surface",
        className,
      )}
      style={{ ...style, left, borderColor: color }}
    />
  );
}

/** 期間の無いタスクの点線の枠(今日の位置に出す)。 */
export function GanttUnsetFrame({ left, draggable = false, className, ...rest }: ComponentProps<"div"> & { left: number; draggable?: boolean }) {
  return (
    <div
      {...rest}
      className={cx(
        "absolute top-1/2 flex h-5 w-32 -translate-y-1/2 items-center overflow-hidden rounded-chip border border-dashed border-ink-sub/50 px-1.5 text-2xs whitespace-nowrap text-ink-sub select-none",
        draggable && "cursor-grab touch-none",
        className,
      )}
      style={{ left }}
    />
  );
}

/** バーの後ろの日付の文字。overdue は期限切れの色。 */
export function GanttBarLabel({ left, overdue = false, children }: { left: number; overdue?: boolean; children: ReactNode }) {
  return (
    <span
      className={cx(
        "pointer-events-none absolute top-1/2 -translate-y-1/2 text-2xs whitespace-nowrap tabular-nums",
        overdue ? "font-medium text-danger-ink" : "text-ink-sub",
      )}
      style={{ left }}
    >
      {children}
    </span>
  );
}

/** マイルストーンの期限の◆。left は◆の中心。 */
export function GanttDiamond({ left, label }: { left: number; label: string }) {
  return (
    <span
      role="img"
      aria-label={label}
      className="absolute top-1/2 size-2.5 -translate-x-1/2 -translate-y-1/2 rotate-45 border border-surface bg-accent"
      style={{ left }}
    />
  );
}
