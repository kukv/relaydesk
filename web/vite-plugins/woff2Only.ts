import type { Plugin } from "vite";

// @fontsource の @font-face は woff2 と woff を併記している(@fontsource-variable は woff2 だけ)。
// 現行ブラウザは全て woff2 に対応しており、woff を出力すると Go バイナリへの embed が無駄に増えるので、CSS から woff の url を外す。
const WOFF_SRC = /,\s*url\([^)]*\.woff\)\s*format\(['"]woff['"]\)/g;
const FONTSOURCE_CSS = /@fontsource(-variable)?\/.*\.css$/;

export function stripWoff(css: string): string {
  const out = css.replace(WOFF_SRC, "");
  if (/\.woff\)/.test(out)) {
    throw new Error("woff2Only: .woff の url を外せませんでした(fontsource の CSS 書式が変わった可能性)");
  }
  return out;
}

// minify 前の fontsource のソースを書き換え、woff が 1 つでも出力されたらビルドを失敗させる
// (書式が変わって黙って効かなくなるのを防ぐ)。
export function woff2Only(): Plugin {
  return {
    name: "woff2-only",
    enforce: "pre",
    transform(code, id) {
      if (!FONTSOURCE_CSS.test(id)) return undefined;
      return stripWoff(code);
    },
    generateBundle(_, bundle) {
      const woff = Object.keys(bundle).filter((fileName) => fileName.endsWith(".woff"));
      if (woff.length > 0) {
        this.error(`woff2Only: .woff が出力されました: ${woff.join(", ")}`);
      }
    },
  };
}
