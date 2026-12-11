import type { MouseEvent } from "react";

// <a href> の修飾キー無しの左クリックだけを SPA 内の遷移にする。修飾キー付きはブラウザに任せ、新しいタブなどで開ける
export function spaClick(e: MouseEvent<HTMLAnchorElement>, onNavigate: (href: string) => void): void {
  if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
  e.preventDefault();
  onNavigate(e.currentTarget.getAttribute("href") ?? "/");
}
