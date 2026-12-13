import type { ButtonHTMLAttributes, ReactNode, TdHTMLAttributes, ThHTMLAttributes } from "react";
import { cx } from "./cx";

// 見本 Main.dc.html の表: 見出しの行(12px・補助の字・薄い地)、本文の行 36px、行の間は薄い線、最後の行は線なし

// minWidth(px)より狭い枠では横にスクロールする(画面が列の数から決める)
export function Table({ className, minWidth, children }: { className?: string; minWidth?: number; children: ReactNode }) {
  return (
    <table
      className={cx(
        "w-full border-separate border-spacing-0 text-ui [&>tbody>tr:last-child>td]:border-b-0",
        className,
      )}
      style={minWidth === undefined ? undefined : { minWidth }}
    >
      {children}
    </table>
  );
}

// ID の列の幅(px): 表示中の最長のキーが折り返さず切れずに収まる幅。th(12px)の ch は td(13px)の字より狭いので px で持つ。
// 1 文字 10px は本文の Inter 13px で英大文字・数字・ハイフンが収まる控えめな値(0.75em 強)。W・M ばかりのキーはわずかに超えるが、セル右の余白(12px)に収まる。24 はセルの左右の余白(px-3)、
// extraPx は ID の前に置く印の分。短いキーでも `ABC-12` 相当の 6 文字は確保する
const KEY_CHAR_PX = 10;
export function keyColumnWidth(keys: string[], extraPx = 0): number {
  const chars = keys.reduce((max, k) => Math.max(max, k.length), 6);
  return chars * KEY_CHAR_PX + 24 + extraPx;
}

export function Th({ className, ...rest }: ThHTMLAttributes<HTMLTableCellElement>) {
  return (
    <th
      scope="col"
      {...rest}
      className={cx("border-b border-line bg-ground px-3 py-1.5 text-left text-xs font-medium text-ink-sub", className)}
    />
  );
}

export function Td({ className, ...rest }: TdHTMLAttributes<HTMLTableCellElement>) {
  return <td {...rest} className={cx("h-9 border-b border-line-soft px-3 align-middle", className)} />;
}

// 表のセルの中で値を変えるボタン(ステータス・担当者など)。枠を持たず、セルの字の位置に合わせて置く。
// Menu・Popover の trigger に渡せるよう、受けた属性をそのまま button に付ける
export function CellButton({ className, type = "button", ...rest }: ButtonHTMLAttributes<HTMLButtonElement>) {
  return (
    <button
      type={type}
      {...rest}
      className={cx(
        "-mx-1.5 flex max-w-full min-w-0 items-center gap-1.5 rounded-control px-1.5 py-1 text-left hover:bg-ink/6 focus-visible:outline-2 focus-visible:outline-accent",
        className,
      )}
    />
  );
}
