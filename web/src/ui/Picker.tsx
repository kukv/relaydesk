import { Check } from "lucide-react";
import { type KeyboardEvent, type ReactNode, type Ref, useEffect, useId, useImperativeHandle, useRef, useState } from "react";
import { cx } from "./cx";

type Props<T> = {
  items: T[];
  getKey: (item: T) => string;
  getLabel: (item: T) => string;
  // 色の点やアバターを付けて描くとき。省くと getLabel の文字だけ
  renderItem?: (item: T) => ReactNode;
  selected: string[];
  multiple?: boolean;
  onChange: (keys: string[]) => void;
  placeholder: string;
  // 渡すと候補を手元で絞らず、入力した文字を知らせる(サーバで探す候補)。IME の変換中は知らせない
  onQueryChange?: (query: string) => void;
  // 候補が無いときの文(省くと「一致する候補がありません」)
  emptyText?: string;
  // 渡すと検索欄を出さず、この文字で絞る(入力欄の @ の後の文字で絞るメンションの候補)。
  // ↑↓ Enter は入力欄の onKeyDown から ref の keyDown に渡す
  query?: string;
  // Dialog の中で、開いたときに検索欄へフォーカスする
  autoFocus?: boolean;
  ref?: Ref<PickerHandle>;
};

export type PickerHandle = {
  // ↑↓ Enter を候補の操作として扱ったら true(呼ぶ側は既定の動きを止める)
  keyDown: (e: KeyboardEvent) => boolean;
};

// 検索欄つきの選択リスト(見本 5 節「メニュー(開いた状態)」)。
// フォーカスは検索欄に置いたまま ↑↓ で候補を動かし、Enter で選ぶ。Esc は包む Popover が閉じる
export function Picker<T>({
  items,
  getKey,
  getLabel,
  renderItem,
  selected,
  multiple = false,
  onChange,
  placeholder,
  onQueryChange,
  emptyText = "一致する候補がありません",
  query: outerQuery,
  autoFocus,
  ref,
}: Props<T>) {
  const id = useId();
  const [ownQuery, setQuery] = useState("");
  const [active, setActive] = useState(0);
  const composing = useRef(false);
  const query = outerQuery ?? ownQuery;
  // 外から渡す文字が変わったら先頭の候補に戻す(検索欄に打ったときと同じ)
  const [lastOuterQuery, setLastOuterQuery] = useState(outerQuery);
  if (outerQuery !== lastOuterQuery) {
    setLastOuterQuery(outerQuery);
    setActive(0);
  }

  const q = query.trim().toLowerCase();
  const visible =
    onQueryChange !== undefined || q === ""
      ? items
      : items.filter((item) => getLabel(item).toLowerCase().includes(q));
  const activeIndex = Math.min(active, visible.length - 1);
  const optionId = (i: number) => `${id}-option-${i}`;

  // フォーカスは検索欄にあるので、強調した候補は自分でスクロールして見せる(jsdom は scrollIntoView を持たない)
  useEffect(() => {
    document.getElementById(`${id}-option-${activeIndex}`)?.scrollIntoView?.({ block: "nearest" });
  }, [id, activeIndex]);

  const choose = (item: T) => {
    const key = getKey(item);
    if (!multiple) {
      onChange([key]);
      return;
    }
    onChange(selected.includes(key) ? selected.filter((k) => k !== key) : [...selected, key]);
  };

  const keyDown = (e: KeyboardEvent): boolean => {
    // 変換確定の Enter で選ばない(Safari は isComposing が偽で keyCode 229)
    if (e.nativeEvent.isComposing || e.keyCode === 229) return false;
    // 候補が無ければ何もしない(入力欄の Enter は改行のまま)
    if (visible.length === 0) return false;
    if (e.key === "ArrowDown") {
      setActive(Math.min(activeIndex + 1, visible.length - 1));
    } else if (e.key === "ArrowUp") {
      setActive(Math.max(activeIndex - 1, 0));
    } else if (e.key === "Enter") {
      const item = visible[activeIndex];
      if (item !== undefined) choose(item);
    } else {
      return false;
    }
    return true;
  };
  useImperativeHandle(ref, () => ({ keyDown }));

  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.nativeEvent.isComposing || e.keyCode === 229) return;
    // 候補が無いときも Enter で包むフォームを送らない
    if (keyDown(e) || e.key === "Enter") e.preventDefault();
  };

  return (
    <div className="flex flex-col text-ui text-ink">
      {outerQuery === undefined && (
        <input
          role="combobox"
          data-autofocus={autoFocus || undefined}
          aria-label={placeholder}
          aria-expanded="true"
          aria-controls={`${id}-list`}
          aria-autocomplete="list"
          aria-activedescendant={activeIndex >= 0 ? optionId(activeIndex) : undefined}
          placeholder={placeholder}
          value={query}
          onChange={(e) => {
            setQuery(e.target.value);
            setActive(0);
            if (!composing.current && !(e.nativeEvent as InputEvent).isComposing) onQueryChange?.(e.target.value);
          }}
          onCompositionStart={() => {
            composing.current = true;
          }}
          onCompositionEnd={(e) => {
            composing.current = false;
            onQueryChange?.(e.currentTarget.value);
          }}
          onKeyDown={onKeyDown}
          className="mb-1 h-[30px] border-0 border-b border-line-soft bg-transparent px-2 text-ui text-ink outline-none placeholder:text-ink-sub"
        />
      )}
      <ul
        id={`${id}-list`}
        role="listbox"
        aria-label={placeholder}
        aria-multiselectable={multiple || undefined}
        className="m-0 flex max-h-64 list-none flex-col overflow-y-auto p-0"
      >
        {visible.map((item, i) => {
          const key = getKey(item);
          const isSelected = selected.includes(key);
          return (
            <li
              key={key}
              id={optionId(i)}
              role="option"
              aria-selected={isSelected}
              // クリックで検索欄のフォーカスを奪わない
              onMouseDown={(e) => e.preventDefault()}
              onMouseMove={() => setActive(i)}
              onClick={() => choose(item)}
              className={cx(
                "flex h-8 cursor-default items-center gap-2 rounded-control px-2 select-none max-[839px]:h-11",
                i === activeIndex && "bg-ink/6",
              )}
            >
              <span className="flex min-w-0 flex-1 items-center gap-2 truncate">
                {renderItem ? renderItem(item) : getLabel(item)}
              </span>
              {isSelected && <Check aria-hidden="true" className="size-3.5 shrink-0 text-accent" strokeWidth={2.4} />}
            </li>
          );
        })}
      </ul>
      {visible.length === 0 && <p className="m-0 px-2 py-1.5 text-xs text-ink-sub">{emptyText}</p>}
    </div>
  );
}
