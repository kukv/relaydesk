import { type ReactNode, type Ref, type TextareaHTMLAttributes, useId } from "react";
import { cx } from "./cx";

type Props = TextareaHTMLAttributes<HTMLTextAreaElement> & {
  // 入力欄の名前(見た目には出さず読み上げだけ)
  label: string;
  // 下の帯の左端に出す道具(ファイルを添付)
  tools?: ReactNode;
  // 下の帯の左に出す短い案内(「Markdown · @ でメンション」)
  hint?: ReactNode;
  // 下の帯の右に出す操作(送信・キャンセル)
  actions: ReactNode;
  // 入力欄の上に重ねるもの(caret の位置に出す候補の目印)。入力欄と同じ左上を原点に置く
  overlay?: ReactNode;
  // 入力欄と下の帯のあいだに出すもの(メンションしたエージェントの設定欄)
  footer?: ReactNode;
  ref?: Ref<HTMLTextAreaElement>;
};

// コメントの入力欄(見本 A-detail の下): 枠の中に枠なしの textarea と、案内・操作の帯
export function CommentBox({ label, tools, hint, actions, overlay, footer, id, rows = 3, className, ref, ...rest }: Props) {
  const autoId = useId();
  const inputId = id ?? autoId;
  return (
    <div className="flex min-w-0 flex-1 flex-col rounded-card border border-line bg-surface focus-within:border-accent focus-within:ring-3 focus-within:ring-accent/20">
      <label htmlFor={inputId} className="sr-only">
        {label}
      </label>
      <div className="relative">
        <textarea
          {...rest}
          ref={ref}
          id={inputId}
          rows={rows}
          className={cx(
            "block w-full resize-none border-0 bg-transparent px-3 py-2.5 text-sm text-ink outline-none placeholder:text-ink-sub disabled:text-ink-sub",
            className,
          )}
        />
        {overlay}
      </div>
      {footer}
      <div className="flex items-center gap-1.5 border-t border-line-soft px-2 py-1.5">
        {tools}
        {hint !== undefined && <span className="text-2xs text-ink-sub">{hint}</span>}
        <span className="flex-1" />
        {actions}
      </div>
    </div>
  );
}
