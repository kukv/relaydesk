import { mockMatchMedia } from "./matchMedia";

// jsdom は scrollTo を持たず、呼ぶたびに「Not implemented」を出す。TanStack Router が遷移のたびに呼ぶので何もしない関数にする
window.scrollTo = (() => {}) as typeof window.scrollTo;

// jsdom は matchMedia を持たない。既定は広い画面(サイドメニュー)にし、スマホの幅を見るテストは mockMatchMedia(true) で差し替える
mockMatchMedia(false);
