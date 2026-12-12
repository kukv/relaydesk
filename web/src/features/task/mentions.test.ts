import { describe, expect, it } from "vitest";
import {
  insertMention,
  mentionQueryAt,
  reconcileMentions,
  toDisplayText,
  toSourceText,
  type MentionCandidate,
} from "./mentions";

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

  it("直前が日本語の文字でも開く", () => {
    expect(mentionQueryAt("確認@た", 4)).toBe("た");
    expect(mentionQueryAt("（@", 2)).toBe("");
  });

  it("全角の ＠ では開かない", () => {
    expect(mentionQueryAt("確認お願いします＠た", 10)).toBeNull();
    expect(mentionQueryAt("＠", 1)).toBeNull();
    expect(mentionQueryAt("こんにちは ＠た", 9)).toBeNull();
  });

  it("@ の後の全角 ＠ は普通の文字として問い合わせに含める", () => {
    expect(mentionQueryAt("@た＠", 3)).toBe("た＠");
  });

  it("直前が英数字やメールに使う記号ならメールアドレスとみなして開かない", () => {
    expect(mentionQueryAt("a@example", 9)).toBeNull();
    expect(mentionQueryAt("hanako.sato@ex", 14)).toBeNull();
    expect(mentionQueryAt("first_last@ex", 13)).toBeNull();
    expect(mentionQueryAt("x-y@ex", 6)).toBeNull();
  });

  it("@ の後に空白が入れば null", () => {
    expect(mentionQueryAt("@た ろう", 5)).toBeNull();
    expect(mentionQueryAt("@た\u3000", 3)).toBeNull();
  });

  it("caret の後ろの文字は見ない", () => {
    expect(mentionQueryAt("@たなか さん", 2)).toBe("た");
  });
});

const cand = (kind: MentionCandidate["kind"], n: string, name: string): MentionCandidate => ({
  kind,
  id: `00000000-0000-4000-8000-0000000000${n}`,
  name,
});
const hanako = cand("user", "b1", "花子");
const dev = cand("team", "b2", "開発");
const sato1 = cand("user", "c1", "佐藤");
const sato2 = cand("user", "c2", "佐藤");
const tok = (c: MentionCandidate) => `<@${c.kind}:${c.id}>`;

describe("toDisplayText", () => {
  it("候補にあるトークンは @名前 に、無いものはトークンのまま", () => {
    const unknown = "<@user:00000000-0000-4000-8000-0000000000ff>";
    const out = toDisplayText(`${tok(hanako)} と ${tok(dev)} と ${unknown}`, [hanako, dev]);
    expect(out).toEqual({ text: `@花子 と @開発 と ${unknown}`, mentions: [hanako, dev] });
  });

  it("往復で元の本文に戻る(同名 2 人・候補に無いトークンを含む)", () => {
    const source = `${tok(sato2)} と ${tok(hanako)} と ${tok(sato1)} と <@agent:zzz>`;
    const shown = toDisplayText(source, [hanako, sato1, sato2]);
    expect(toSourceText(shown.text, shown.mentions)).toBe(source);
  });
});

describe("toSourceText", () => {
  it("長い名前から当てる(前方一致)", () => {
    const yamada = cand("user", "d1", "山田");
    const yamadaHanako = cand("user", "d2", "山田 花子");
    const text = "@山田 花子 さんと @山田";
    expect(toSourceText(text, [yamadaHanako, yamada])).toBe(`${tok(yamadaHanako)} さんと ${tok(yamada)}`);
  });

  it("mentions に無い @花子 はそのまま", () => {
    expect(toSourceText("@花子 さん", [])).toBe("@花子 さん");
    expect(toSourceText("@花子 と @花子", [hanako])).toBe(`${tok(hanako)} と @花子`);
  });
});

describe("insertMention", () => {
  it("@query を @名前 に置き換え、caret を空白の後ろに置く", () => {
    const text = "確認を @た お願いします";
    const caret = "確認を @た".length;
    const out = insertMention(text, caret, "た", hanako, []);
    expect(out.text).toBe("確認を @花子  お願いします");
    expect(out.caret).toBe("確認を @花子 ".length);
    expect(out.mentions).toEqual([hanako]);
  });

  it("行頭の @ だけでも置き換える", () => {
    expect(insertMention("@", 1, "", dev, [])).toEqual({ text: "@開発 ", caret: "@開発 ".length, mentions: [dev] });
  });

  it("同名の相手を文中の位置に合う順で mentions に入れる", () => {
    const first = insertMention("@", 1, "", sato2, []);
    const second = insertMention(`@${first.text}`, 1, "", sato1, first.mentions);
    expect(second.mentions).toEqual([sato1, sato2]);
    expect(toSourceText(second.text, second.mentions)).toBe(`${tok(sato1)} ${tok(sato2)} `);
  });

  it("置き換える範囲が既存の @名前 に掛かるとき、そのメンションを外す", () => {
    // 「@花子」の @花 の後ろに caret がある
    const out = insertMention("@花子 さん", 2, "花", dev, [hanako]);
    expect(out.text).toBe("@開発 子 さん");
    expect(out.mentions).toEqual([dev]);
    expect(toSourceText(out.text, out.mentions)).toBe(`${tok(dev)} 子 さん`);
  });
});

describe("reconcileMentions", () => {
  it("消した @名前 のメンションを外す(同名なら消した方を外す)", () => {
    const text = "@佐藤 と @佐藤 さん";
    const next = " と @佐藤 さん";
    expect(reconcileMentions(text, next, [sato1, sato2], 0)).toEqual([sato2]);
    // 繰り返しで位置が決まらない差分でも caret で決める
    expect(reconcileMentions("@佐藤 @佐藤 ", "@佐藤 ", [sato1, sato2], 0)).toEqual([sato2]);
    expect(reconcileMentions("@佐藤 @佐藤 ", "@佐藤 ", [sato1, sato2], 4)).toEqual([sato1]);
  });

  it("名前の中を変えたらメンションを外す(普通の文字になる)", () => {
    expect(reconcileMentions("@花子 さん", "@花x子 さん", [hanako], 3)).toEqual([]);
    expect(reconcileMentions("@花子 さん", "@花 さん", [hanako], 2)).toEqual([]);
  });

  it("メンションを消した後に打った @花子 は普通の文字のまま", () => {
    const removed = reconcileMentions("@花子 さん", " さん", [hanako], 0);
    expect(removed).toEqual([]);
    const typed = reconcileMentions(" さん", "@花子 さん", removed, 3);
    expect(toSourceText("@花子 さん", typed)).toBe("@花子 さん");
  });

  it("名前の外だけの変更ではメンションを残す", () => {
    expect(reconcileMentions("@花子 さん", "@花子 さんへ", [hanako], 7)).toEqual([hanako]);
    expect(reconcileMentions("@花子 さん", "確認 @花子 さん", [hanako], 3)).toEqual([hanako]);
    expect(reconcileMentions("@花子 さん", "@花子さん", [hanako], 3)).toEqual([hanako]);
    // caret が分からない(添付の差し込み)
    expect(reconcileMentions("@花子 さん", "@花子 [a](attachment:x) さん", [hanako])).toEqual([hanako]);
  });
});
