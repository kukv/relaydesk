import { describe, expect, it } from "vitest";
import { highlight } from "./highlight";

describe("highlight", () => {
  it("「添付」で「添付ファイル」の先頭が一致する", () => {
    expect(highlight("添付ファイル", "添付")).toEqual([
      { text: "添付", match: true },
      { text: "ファイル", match: false },
    ]);
  });

  it("大文字小文字を区別せず、元の文字のまま返す。一致は全部", () => {
    expect(highlight("OIDC と oidc の設定", "Oidc")).toEqual([
      { text: "OIDC", match: true },
      { text: " と ", match: false },
      { text: "oidc", match: true },
      { text: " の設定", match: false },
    ]);
  });

  it("一致しなければ全体を 1 つの一致しない部分で返す", () => {
    expect(highlight("ログイン画面", "添付")).toEqual([{ text: "ログイン画面", match: false }]);
  });

  it("キーワードは前後の空白を除いて比べ、空なら強調しない", () => {
    expect(highlight("…画像の添付…", " 添付 ")).toEqual([
      { text: "…画像の", match: false },
      { text: "添付", match: true },
      { text: "…", match: false },
    ]);
    expect(highlight("添付", "  ")).toEqual([{ text: "添付", match: false }]);
  });
});
