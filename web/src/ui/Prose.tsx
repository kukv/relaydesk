import type { ReactNode } from "react";
import { cx } from "./cx";

// Markdown を描いた本文の文字組み(見本 A-detail の本文: 14px・行間 1.75)。
// 中身は react-markdown が作る素の要素なので、子孫の要素ごとにここで形を付ける
export function Prose({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <div
      className={cx(
        "flex flex-col gap-2.5 text-sm leading-7 text-ink break-words",
        "[&_h1]:m-0 [&_h1]:mt-1.5 [&_h1]:text-base [&_h1]:font-semibold",
        "[&_h2]:m-0 [&_h2]:mt-1.5 [&_h2]:text-base [&_h2]:font-semibold",
        "[&_h3]:m-0 [&_h3]:mt-1.5 [&_h3]:text-sm [&_h3]:font-semibold",
        "[&_h4]:m-0 [&_h4]:text-sm [&_h4]:font-semibold [&_h5]:m-0 [&_h5]:text-sm [&_h6]:m-0 [&_h6]:text-sm",
        "[&_p]:m-0 [&_blockquote]:m-0 [&_blockquote]:border-l-2 [&_blockquote]:border-line [&_blockquote]:pl-3 [&_blockquote]:text-ink-sub",
        "[&_ul]:m-0 [&_ul]:list-disc [&_ul]:pl-5 [&_ol]:m-0 [&_ol]:list-decimal [&_ol]:pl-5",
        // チェックリストの項目は点を出さず、チェックボックスを点の位置に置く
        "[&_li:has(>input)]:-ml-5 [&_li:has(>input)]:list-none [&_li>input]:mr-1.5 [&_li>input]:accent-accent",
        "[&_a]:text-accent-hover [&_a]:underline",
        "[&_code]:rounded-chip [&_code]:bg-ink/6 [&_code]:px-1 [&_code]:font-mono [&_code]:text-xs",
        "[&_pre]:m-0 [&_pre]:overflow-x-auto [&_pre]:rounded-card [&_pre]:bg-ink/6 [&_pre]:p-3 [&_pre_code]:bg-transparent [&_pre_code]:p-0",
        "[&_table]:border-separate [&_table]:border-spacing-0 [&_table]:overflow-hidden [&_table]:rounded-card [&_table]:border [&_table]:border-line [&_table]:text-ui",
        "[&_th]:border-b [&_th]:border-line [&_th]:bg-ground [&_th]:px-3 [&_th]:py-1.5 [&_th]:text-left [&_th]:font-medium [&_th]:text-ink-sub",
        "[&_td]:border-b [&_td]:border-line-soft [&_td]:px-3 [&_td]:py-1.5 [&_tr:last-child>td]:border-b-0",
        "[&_hr]:m-0 [&_hr]:border-line [&_img]:max-w-full",
        className,
      )}
    >
      {children}
    </div>
  );
}
