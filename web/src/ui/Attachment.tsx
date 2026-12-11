import { FileText, Image } from "lucide-react";
import type { ButtonHTMLAttributes } from "react";
import { cx } from "./cx";
import { Spinner } from "./Spinner";

// 添付の見た目(本文・コメント・添付の一覧で共通)

type ButtonProps = ButtonHTMLAttributes<HTMLButtonElement> & {
  // 画像の添付か(アイコンを変える)
  image?: boolean;
  // URL を取っている間
  loading?: boolean;
};

// 添付を開くボタン。文中のリンクと同じ見た目(アクセントの文字と下線)に、ファイルの印を付ける
export function AttachmentButton({ image = false, loading = false, className, children, ...rest }: ButtonProps) {
  const Icon = image ? Image : FileText;
  return (
    <button
      type="button"
      {...rest}
      aria-busy={loading ? "true" : undefined}
      className={cx(
        "inline-flex max-w-full items-center gap-1 rounded-chip text-left text-accent-hover underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent",
        className,
      )}
    >
      {loading ? (
        <Spinner decorative className="size-3.5" />
      ) : (
        <Icon aria-hidden="true" className="size-3.5 shrink-0" strokeWidth={1.8} />
      )}
      <span className="min-w-0 truncate">{children}</span>
    </button>
  );
}

// 開けない添付(消された・URL を取れない)。名前だけを弱い色で出す
export function AttachmentName({ image = false, children }: { image?: boolean; children: string }) {
  const Icon = image ? Image : FileText;
  return (
    <span className="inline-flex items-center gap-1 text-ink-sub">
      <Icon aria-hidden="true" className="size-3.5 shrink-0" strokeWidth={1.8} />
      {children}
    </span>
  );
}

// 本文・コメントに描く添付の画像。幅は親に合わせ、高さは抑える
export function AttachmentPicture({ src, alt }: { src: string; alt: string }) {
  return <img src={src} alt={alt} className="block max-h-96 max-w-full rounded-card border border-line-soft" />;
}
