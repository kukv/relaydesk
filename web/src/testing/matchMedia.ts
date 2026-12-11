import { NARROW_QUERY } from "../app/useIsNarrow";

// テスト用に matchMedia を差し替える(jsdom は持たない)。幅の問い合わせだけが narrow に従い、
// 他(prefers-color-scheme 等)は一致しない
export function mockMatchMedia(narrow: boolean): void {
  window.matchMedia = (query: string) =>
    ({
      matches: query === NARROW_QUERY ? narrow : false,
      media: query,
      onchange: null,
      addEventListener: () => {},
      removeEventListener: () => {},
      addListener: () => {},
      removeListener: () => {},
      dispatchEvent: () => false,
    }) as MediaQueryList;
}
