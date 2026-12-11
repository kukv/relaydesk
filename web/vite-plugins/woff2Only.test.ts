import { describe, expect, it, vi } from "vitest";
import { stripWoff, woff2Only } from "./woff2Only";

const face = `@font-face {
  font-family: 'Inter Variable';
  src: url(./files/x-0-400-normal.woff2) format('woff2'), url(./files/x-0-400-normal.woff) format('woff');
}`;

describe("stripWoff", () => {
  it("woff の url を外し woff2 だけを残す", () => {
    const out = stripWoff(face);
    expect(out).toContain("src: url(./files/x-0-400-normal.woff2) format('woff2');");
    expect(out).not.toMatch(/\.woff\)/);
  });

  it("woff を含まない CSS はそのまま", () => {
    const css = "a{color:red}";
    expect(stripWoff(css)).toBe(css);
  });

  it("置換後も .woff) が残る @font-face があれば投げる", () => {
    const odd = face.replace("format('woff')", 'format("woff-legacy")');
    expect(() => stripWoff(odd)).toThrow(/woff/);
  });
});

describe("woff2Only", () => {
  type GenerateBundle = (this: { error: (msg: string) => never }, ...args: unknown[]) => void;

  function runGenerateBundle(fileNames: string[]) {
    const error = vi.fn((msg: string): never => {
      throw new Error(msg);
    });
    const bundle = Object.fromEntries(
      fileNames.map((fileName) => [fileName, { type: "asset", fileName }]),
    );
    const hook = woff2Only().generateBundle as GenerateBundle;
    try {
      hook.call({ error }, {}, bundle, false);
    } catch {
      // error が投げた分は呼び出し回数で確かめる
    }
    return error;
  }

  it("generateBundle で .woff が出力されていたら失敗させる", () => {
    expect(runGenerateBundle(["assets/a.woff2", "assets/a.woff"])).toHaveBeenCalledTimes(1);
  });

  it("generateBundle で woff2 だけなら何もしない", () => {
    expect(runGenerateBundle(["assets/a.woff2", "assets/index.css"])).not.toHaveBeenCalled();
  });

  it("transform は fontsource の CSS だけを書き換える", () => {
    type Transform = (code: string, id: string) => string | undefined;
    const transform = woff2Only().transform as Transform;
    expect(transform(face, "/x/node_modules/@fontsource-variable/inter/index.css")).not.toMatch(
      /\.woff\)/,
    );
    expect(transform(face, "/x/node_modules/@fontsource/inter/400.css")).not.toMatch(/\.woff\)/);
    expect(transform(face, "/x/src/theme/index.css")).toBeUndefined();
  });
});
