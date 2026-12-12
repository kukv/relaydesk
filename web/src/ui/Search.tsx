import { Search } from "lucide-react";
import { type InputHTMLAttributes, type MouseEvent, type ReactNode, useId } from "react";
import { cx } from "./cx";
import { Kbd } from "./Kbd";

// 検索ダイアログの部品(見本 A-search)。データの取得と一致の判定は画面が持ち、ここは見た目だけ

/** 虫眼鏡 + 枠なしの検索欄 + 右の付け足し(ワークスペース名・Esc など)。label は読み上げだけ。 */
export function SearchField({
  label,
  trailing,
  className,
  ...rest
}: Omit<InputHTMLAttributes<HTMLInputElement>, "type"> & { label: string; trailing?: ReactNode }) {
  const id = useId();
  return (
    <div className="flex items-center gap-2.5 border-b border-line px-3.5 py-3">
      <Search aria-hidden="true" className="size-4 shrink-0 text-ink-sub" strokeWidth={1.8} />
      <label htmlFor={id} className="sr-only">
        {label}
      </label>
      <input
        {...rest}
        id={id}
        type="search"
        autoComplete="off"
        className={cx(
          // ブラウザ既定の消去ボタン(×)は出さない(ダイアログの閉じるボタンと二重になる)
          "min-w-0 flex-1 border-0 bg-transparent text-base text-ink outline-none placeholder:text-ink-sub [&::-webkit-search-cancel-button]:appearance-none",
          className,
        )}
      />
      {trailing}
    </div>
  );
}

/** 結果の一覧(listbox)。検索欄(combobox)の aria-controls が id を指す。中は SearchGroup。 */
export function SearchResults({ id, label, children }: { id: string; label: string; children: ReactNode }) {
  return (
    <div id={id} role="listbox" aria-label={label} className="flex flex-col">
      {children}
    </div>
  );
}

/** 結果のまとまり(タスク / コメント)。見出しの「N 件」は group の名前でも読む。 */
export function SearchGroup({ label, count, children }: { label: string; count: number; children: ReactNode }) {
  return (
    <div role="group" aria-label={`${label} ${count} 件`} className="flex flex-col gap-0.5 not-first:mt-1 not-first:border-t not-first:border-line-soft">
      <div aria-hidden="true" className="flex justify-between px-2 pt-2 pb-1 text-2xs font-semibold text-ink-sub">
        {label}
        <span className="font-normal tabular-nums">{count} 件</span>
      </div>
      {children}
    </div>
  );
}

/**
 * 結果の 1 行(option の役割を持つリンク。中に別の操作を入れない)。選んでいる行は accent-soft の地と
 * aria-selected・aria-current="true"、右に Enter の印。検索欄の aria-activedescendant が id を指す。
 */
export function SearchResultLink({
  id,
  href,
  active,
  icon,
  onClick,
  onMouseMove,
  children,
}: {
  id?: string;
  href: string;
  active: boolean;
  icon: ReactNode;
  onClick: (e: MouseEvent<HTMLAnchorElement>) => void;
  onMouseMove?: () => void;
  children: ReactNode;
}) {
  return (
    <a
      id={id}
      href={href}
      role="option"
      aria-selected={active}
      aria-current={active ? "true" : undefined}
      // 検索欄のフォーカスを保ったまま ↑↓ で動かすので、行は Tab で止めない
      tabIndex={-1}
      onClick={onClick}
      onMouseMove={onMouseMove}
      className={cx(
        "flex min-h-11 items-center gap-2.5 rounded-control p-2 text-ink min-[840px]:min-h-0",
        active && "bg-accent-soft",
      )}
    >
      <span className="flex shrink-0 text-ink-sub">{icon}</span>
      <span className="flex min-w-0 flex-1 items-center gap-2.5">{children}</span>
      {active && (
        <span aria-hidden="true" className="max-[839px]:hidden">
          <Kbd>↵</Kbd>
        </span>
      )}
    </a>
  );
}

/** 一致した部分を mark で強調した文字。parts は features/search/highlight の結果。 */
export function Highlight({ parts }: { parts: { text: string; match: boolean }[] }) {
  return (
    <>
      {parts.map((p, i) =>
        p.match ? (
          <mark key={i} className="rounded-chip bg-highlight text-ink">
            {p.text}
          </mark>
        ) : (
          p.text
        ),
      )}
    </>
  );
}

/** 結果の代わりに出す一文(入力を待つ・0 件・失敗・読み込み中)。 */
export function SearchMessage({ children }: { children: ReactNode }) {
  return <p className="m-0 px-2 py-3 text-xs text-ink-sub">{children}</p>;
}

/** 下の帯の操作の案内(↑↓ 選ぶ / ↵ 開く / Esc 閉じる)。 */
export function SearchHint({ keys, label }: { keys: string[]; label: string }) {
  return (
    <span className="flex items-center gap-1">
      {keys.map((k) => (
        <Kbd key={k}>{k}</Kbd>
      ))}
      {label}
    </span>
  );
}
