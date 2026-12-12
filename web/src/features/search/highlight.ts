/** 一致部分の強調のために text を区切る。大文字小文字は区別せず、q は前後の空白を除いて比べる。一致の判定はサーバが済ませており、これは表示だけ。 */
export function highlight(text: string, q: string): { text: string; match: boolean }[] {
  const needle = q.trim().toLowerCase();
  if (needle === "") return [{ text, match: false }];
  const parts: { text: string; match: boolean }[] = [];
  let start = 0;
  let i = 0;
  while (i + needle.length <= text.length) {
    if (text.slice(i, i + needle.length).toLowerCase() === needle) {
      if (i > start) parts.push({ text: text.slice(start, i), match: false });
      parts.push({ text: text.slice(i, i + needle.length), match: true });
      i += needle.length;
      start = i;
    } else {
      i++;
    }
  }
  if (start < text.length || parts.length === 0) parts.push({ text: text.slice(start), match: false });
  return parts;
}
