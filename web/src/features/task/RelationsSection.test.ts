import { describe, expect, it } from "vitest";
import { relationLabel } from "./RelationsSection";

describe("relationLabel", () => {
  it.each([
    ["blocks", "outgoing", "ブロックしている"],
    ["blocks", "incoming", "ブロックされている"],
    ["duplicate", "outgoing", "重複元"],
    ["duplicate", "incoming", "重複"],
    ["cloned", "outgoing", "複製元"],
    ["cloned", "incoming", "複製"],
    ["related", "outgoing", "関連"],
    ["related", "incoming", "関連"],
  ] as const)("%s / %s は「%s」", (kind, direction, label) => {
    expect(relationLabel({ kind, direction })).toBe(label);
  });
});
