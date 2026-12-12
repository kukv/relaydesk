import type { AnchorHTMLAttributes, ButtonHTMLAttributes } from "react";
import { cx } from "./cx";
import { Spinner } from "./Spinner";

type Variant = "primary" | "secondary" | "ghost" | "danger";
type Size = "sm" | "md";

type Props = ButtonHTMLAttributes<HTMLButtonElement> & {
  variant: Variant;
  size?: Size;
  loading?: boolean;
};

const variants = {
  primary:
    "bg-accent font-semibold text-on-accent hover:bg-accent-hover disabled:bg-line disabled:text-ink-sub",
  secondary:
    "border border-line bg-surface text-ink hover:border-ink/20 hover:bg-ground disabled:border-line-soft disabled:bg-surface disabled:text-ink-sub",
  ghost: "text-ink hover:bg-ink/8 disabled:bg-transparent disabled:text-ink-sub",
  // 危険の「地」(danger)に白い文字を載せない(§3)。字の色(danger-ink)を地に使う
  danger:
    "bg-danger-ink font-semibold text-on-accent hover:bg-danger-ink/85 disabled:bg-line disabled:text-ink-sub",
};

const sizes = {
  sm: "h-[26px] px-2.5 text-xs",
  md: "h-8 px-3 text-ui",
};

function buttonClass(variant: Variant, size: Size, className: string | undefined) {
  return cx(
    "inline-flex shrink-0 items-center justify-center gap-2 rounded-control whitespace-nowrap disabled:cursor-not-allowed focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent",
    variants[variant],
    sizes[size],
    className,
  );
}

export function Button({
  variant,
  size = "md",
  loading = false,
  type = "button",
  className,
  disabled,
  children,
  ...rest
}: Props) {
  return (
    <button
      {...rest}
      type={type}
      disabled={disabled || loading}
      aria-busy={loading ? "true" : undefined}
      className={buttonClass(variant, size, className)}
    >
      {loading && <Spinner decorative />}
      {children}
    </button>
  );
}

type LinkProps = AnchorHTMLAttributes<HTMLAnchorElement> & {
  variant: Variant;
  size?: Size;
};

/** ボタンの見た目のリンク(別の画面・外部のページへ移るもの)。無効と読み込み中は持たない。 */
export function ButtonLink({ variant, size = "md", className, children, ...rest }: LinkProps) {
  return (
    <a {...rest} className={buttonClass(variant, size, className)}>
      {children}
    </a>
  );
}
