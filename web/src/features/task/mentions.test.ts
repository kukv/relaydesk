import { describe, expect, it } from "vitest";
import { insertMention, mentionQueryAt } from "./mentions";

const id = "00000000-0000-4000-8000-0000000000a1";

describe("mentionQueryAt", () => {
  it("caret の前が @ + 空白を含まない文字列なら、その文字列を返す", () => {
    expect(mentionQueryAt("こんにちは @た", 9)).toBe("た");
    expect(mentionQueryAt("@", 1)).toBe("");
    expect(mentionQueryAt("よろしく\n@sa", 8)).toBe("sa");
  });

  it("メールアドレスの途中では null", () => {
    expect(mentionQueryAt("hanako@example.com", 10)).toBeNull();
    expect(mentionQueryAt("hanako@", 7)).toBeNull();
  });

  it("全角の ＠ でも開き、直前が日本語の文字でも開く", () => {
    expect(mentionQueryAt("確認お願いします＠た", 10)).toBe("た");
    expect(mentionQueryAt("確認@た", 4)).toBe("た");
    expect(mentionQueryAt("（＠", 2)).toBe("");
  });

  it("直前が英数字やメールに使う記号ならメールアドレスとみなして開かない", () => {
    expect(mentionQueryAt("a@example", 9)).toBeNull();
    expect(mentionQueryAt("hanako.sato@ex", 14)).toBeNull();
    expect(mentionQueryAt("first_last@ex", 13)).toBeNull();
    expect(mentionQueryAt("x-y@ex", 6)).toBeNull();
    expect(mentionQueryAt("a＠b", 3)).toBeNull();
  });

  it("@ の後に空白が入れば null", () => {
    expect(mentionQueryAt("@た ろう", 5)).toBeNull();
    expect(mentionQueryAt("@た\u3000", 3)).toBeNull();
  });

  it("caret の後ろの文字は見ない", () => {
    expect(mentionQueryAt("@たなか さん", 2)).toBe("た");
  });
});

describe("insertMention", () => {
  it("@query をトークンに置き換え、caret をトークンの後ろに置く", () => {
    const text = "確認を @た お願いします";
    const caret = "確認を @た".length;
    const out = insertMention(text, caret, "た", { kind: "user", id });
    expect(out.text).toBe(`確認を <@user:${id}>  お願いします`);
    expect(out.caret).toBe(`確認を <@user:${id}> `.length);
  });

  it("全角の ＠query もトークンに置き換える", () => {
    const out = insertMention("確認お願いします＠た", 10, "た", { kind: "user", id });
    expect(out).toEqual({ text: `確認お願いします<@user:${id}> `, caret: `確認お願いします<@user:${id}> `.length });
  });

  it("行頭の @ だけでもトークンにする", () => {
    const out = insertMention("@", 1, "", { kind: "team", id });
    expect(out).toEqual({ text: `<@team:${id}> `, caret: `<@team:${id}> `.length });
  });
});
