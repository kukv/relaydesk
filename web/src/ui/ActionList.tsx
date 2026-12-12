import { ChevronRight } from "lucide-react";
import { cx } from "./cx";

type Props = {
  items: { key: string; label: string; onSelect: () => void }[];
  className?: string;
};

// Popover の中で次の段(Picker など)へ進む項目の一覧。行は Menu の項目と同じ 32px
export function ActionList({ items, className }: Props) {
  return (
    <ul className={cx("m-0 flex list-none flex-col p-0 text-ui text-ink", className)}>
      {items.map((item) => (
        <li key={item.key}>
          <button
            type="button"
            onClick={item.onSelect}
            className="flex h-8 w-full items-center gap-2 rounded-control px-2 text-left select-none hover:bg-ink/6 focus-visible:bg-ink/6 focus-visible:outline-none"
          >
            <span className="flex-1 truncate">{item.label}</span>
            <ChevronRight aria-hidden="true" className="size-3.5 shrink-0 text-ink-sub" strokeWidth={2} />
          </button>
        </li>
      ))}
    </ul>
  );
}
