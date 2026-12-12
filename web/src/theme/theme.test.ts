import { afterEach, describe, expect, it, vi } from "vitest";
import { activateTheme, applyTheme, getThemePref, setThemePref } from "./theme";

// prefers-color-scheme の値と変化を差し替える matchMedia
function stubMatchMedia(dark: boolean) {
  const listeners = new Set<(e: MediaQueryListEvent) => void>();
  const mql = {
    matches: dark,
    media: "(prefers-color-scheme: dark)",
    addEventListener: (_: string, l: (e: MediaQueryListEvent) => void) => listeners.add(l),
    removeEventListener: (_: string, l: (e: MediaQueryListEvent) => void) => listeners.delete(l),
  };
  vi.stubGlobal("matchMedia", () => mql);
  return {
    change(next: boolean) {
      mql.matches = next;
      listeners.forEach((l) => l({ matches: next } as MediaQueryListEvent));
    },
    listenerCount: () => listeners.size,
  };
}

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
  delete document.documentElement.dataset.theme;
});

describe("テーマ", () => {
  it("setThemePref は localStorage に保存し、getThemePref で読める", () => {
    expect(getThemePref()).toBe("system");
    setThemePref("dark");
    expect(localStorage.getItem("relaydesk.theme")).toBe("dark");
    expect(getThemePref()).toBe("dark");
  });

  it("知らない値が保存されていたら system として扱う", () => {
    localStorage.setItem("relaydesk.theme", "blue");
    expect(getThemePref()).toBe("system");
  });

  it("light / dark はそのまま data-theme に付ける", () => {
    stubMatchMedia(true);
    applyTheme("light");
    expect(document.documentElement.dataset.theme).toBe("light");
  });

  it("system は OS の設定に従い、変化に追従し、解除関数で購読をやめる", () => {
    const media = stubMatchMedia(true);
    const stop = applyTheme("system");
    expect(document.documentElement.dataset.theme).toBe("dark");

    media.change(false);
    expect(document.documentElement.dataset.theme).toBe("light");

    stop();
    expect(media.listenerCount()).toBe(0);
    media.change(true);
    expect(document.documentElement.dataset.theme).toBe("light");
  });

  it("activateTheme で選び直すと、前の system の購読をやめる(OS の変化で上書きしない)", () => {
    const media = stubMatchMedia(false);
    activateTheme("system");
    expect(document.documentElement.dataset.theme).toBe("light");

    activateTheme("dark");
    expect(media.listenerCount()).toBe(0);
    media.change(false);
    expect(document.documentElement.dataset.theme).toBe("dark");
  });
});
