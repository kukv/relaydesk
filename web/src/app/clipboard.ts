import { showNotice } from "./notice";

// 文字列をクリップボードへ写し、結果を通知で知らせる
export async function copyText(text: string) {
  try {
    await navigator.clipboard.writeText(text);
    showNotice("コピーしました");
  } catch {
    showNotice("コピーできませんでした");
  }
}
