// タスクのキーとタイトルからブランチ名を作る。キーを小文字にし、タイトルの英数字だけをスラッグにして続ける。
// スラッグは 40 文字までで、末尾の `-` は残さない。スラッグが空ならキーの小文字だけ
const maxSlug = 40;

export function branchName(key: string, title: string): string {
  const slug = title
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, maxSlug)
    .replace(/-+$/, "");
  const prefix = key.toLowerCase();
  return slug === "" ? prefix : `${prefix}-${slug}`;
}
