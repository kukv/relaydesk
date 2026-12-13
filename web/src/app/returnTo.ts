// サインインの前に開こうとした画面(承認画面など)へ、サインインの後に戻すための記憶。
// IdP への移動で SPA の state は消えるので、同じタブの sessionStorage に置く。
const KEY = "relaydesk:returnTo";

/** サインインの後に戻る場所(パス + クエリ)を覚える。ルート(/)は既定の行き先なので覚えず、前の記憶も消す。 */
export function rememberReturnTo(path: string): void {
  if (path === "/") {
    // 前に覚えた古い戻り先(開かずに終えた承認画面など)を持ち越さない
    sessionStorage.removeItem(KEY);
    return;
  }
  sessionStorage.setItem(KEY, path);
}

/** 覚えた戻り先を取り出して消す。無いとき・SPA の外へ出る値(//host や \\host)のときは "/"。 */
export function takeReturnTo(): string {
  const path = sessionStorage.getItem(KEY);
  sessionStorage.removeItem(KEY);
  if (path === null || !path.startsWith("/") || path.startsWith("//") || path.startsWith("/\\")) {
    return "/";
  }
  return path;
}
