import { GripVertical } from "lucide-react";
import { useId, type ButtonHTMLAttributes, type CSSProperties, type ReactNode, type Ref } from "react";
import { cx } from "./cx";

// 見本 A-settings の節: 見出し・説明・右上の操作、下に中身
// headingRef を渡すと見出しにフォーカスを移せる(押したボタンが消えた後の行き先など)
export function SettingsSection({
  title,
  description,
  action,
  headingRef,
  children,
}: {
  title: string;
  description?: string;
  action?: ReactNode;
  headingRef?: Ref<HTMLHeadingElement>;
  children: ReactNode;
}) {
  const headingId = useId();
  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <h2
            id={headingId}
            ref={headingRef}
            tabIndex={headingRef === undefined ? undefined : -1}
            className="m-0 text-base font-semibold outline-none"
          >
            {title}
          </h2>
          {description !== undefined && <p className="m-0 text-xs text-ink-sub">{description}</p>}
        </div>
        {action}
      </div>
      {children}
    </section>
  );
}

// 枠つきの行の一覧(見本 A-settings の表の行の形)
export function RowList({ label, children }: { label: string; children: ReactNode }) {
  return (
    <ul aria-label={label} className="m-0 flex list-none flex-col rounded-card border border-line bg-surface p-0">
      {children}
    </ul>
  );
}

// 行。並べ替えの行は ref と style(ドラッグ中の位置)を受け、掴んでいる間は浮かせる。
// 地は RowList が塗る。行にも塗ると最初と最後の行の四角い角が枠の丸みを覆うので、浮かせている間だけ塗る
export function RowItem({
  children,
  ref,
  style,
  dragging = false,
}: {
  children: ReactNode;
  ref?: Ref<HTMLLIElement>;
  style?: CSSProperties;
  dragging?: boolean;
}) {
  return (
    <li
      ref={ref}
      style={style}
      className={cx(
        "flex min-h-10 flex-wrap items-center gap-2.5 border-b border-line-soft px-3 py-1.5 last:border-b-0",
        dragging && "relative z-10 bg-surface shadow-overlay",
      )}
    >
      {children}
    </li>
  );
}

// 並べ替えのつまみ。ドラッグとキーボード(Space で掴み、矢印で動かす)の口を素通しする
export function SortHandle({
  label,
  ref,
  ...rest
}: Omit<ButtonHTMLAttributes<HTMLButtonElement>, "children"> & { label: string; ref?: Ref<HTMLButtonElement> }) {
  return (
    <button
      {...rest}
      ref={ref}
      type="button"
      aria-label={label}
      className="inline-flex size-[26px] shrink-0 cursor-grab touch-none items-center justify-center rounded-control text-ink-sub hover:bg-ink/8 hover:text-ink focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent"
    >
      <GripVertical aria-hidden="true" className="size-3.5" strokeWidth={2} />
    </button>
  );
}

export type SettingsNavItem = { value: string; label: string; href: string; note?: string };

// 設定の項目(見本 A-settings の左の縦のメニュー)。狭い画面では横に並べて折り返す
export function SettingsNav({
  label,
  items,
  value,
  onSelect,
}: {
  label: string;
  items: SettingsNavItem[];
  value: string;
  // 修飾キーなしの左クリックで既定の遷移を止めて呼ぶ(ui/Tabs と同じ)
  onSelect?: (item: SettingsNavItem) => void;
}) {
  return (
    <nav aria-label={label} className="flex flex-wrap gap-1 min-[840px]:w-48 min-[840px]:shrink-0 min-[840px]:flex-col">
      {items.map((item) => {
        const current = item.value === value;
        return (
          <a
            key={item.value}
            href={item.href}
            aria-current={current ? "page" : undefined}
            onClick={(e) => {
              if (!onSelect || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
              e.preventDefault();
              onSelect(item);
            }}
            className={cx(
              "flex min-h-8 items-center justify-between gap-2 rounded-control px-2.5 text-ui no-underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent",
              current ? "bg-accent-soft font-semibold text-accent-hover" : "text-ink hover:bg-ink/8",
            )}
          >
            {item.label}
            {item.note !== undefined && <span className="text-2xs text-ink-sub">{item.note}</span>}
          </a>
        );
      })}
    </nav>
  );
}
