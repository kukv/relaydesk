export type ThemePref = "light" | "dark" | "system";

const STORAGE_KEY = "relaydesk.theme";

export function getThemePref(): ThemePref {
  const v = localStorage.getItem(STORAGE_KEY);
  return v === "light" || v === "dark" || v === "system" ? v : "system";
}

export function setThemePref(p: ThemePref): void {
  localStorage.setItem(STORAGE_KEY, p);
}

// <html data-theme> を付ける。system のときは OS の設定(prefers-color-scheme)の変化に追従し、
// 返した関数で購読をやめる。
export function applyTheme(p: ThemePref): () => void {
  const root = document.documentElement;
  if (p !== "system") {
    root.dataset.theme = p;
    return () => {};
  }
  const media = matchMedia("(prefers-color-scheme: dark)");
  const sync = () => {
    root.dataset.theme = media.matches ? "dark" : "light";
  };
  sync();
  media.addEventListener("change", sync);
  return () => media.removeEventListener("change", sync);
}
