import { cx } from "./cx";

type Props = {
  items: { value: string; label: string; href?: string }[];
  value: string;
  // 渡すと、修飾キーなしの左クリックで既定の遷移を止めて呼ぶ(画面が router の navigate を渡して SPA 内で遷移する)。
  // ⌘・Ctrl・Shift・Alt 付きのクリックはブラウザに任せ、新しいタブなどで開ける
  onSelect?: (value: string) => void;
};

// 見本 5 節「タブ」: 画面の中の行き先を並べるリンク。選択中は下線(accent 2px)
export function Tabs({ items, value, onSelect }: Props) {
  return (
    <div className="flex gap-[18px] border-b border-line text-ui">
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
              onSelect(item.value);
            }}
            className={cx(
              "py-1.5 no-underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent",
              current ? "font-semibold text-ink shadow-[inset_0_-2px_0_var(--color-accent)]" : "text-ink-sub hover:text-ink",
            )}
          >
            {item.label}
          </a>
        );
      })}
    </div>
  );
}
