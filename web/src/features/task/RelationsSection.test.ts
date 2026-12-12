import { describe, expect, it } from "vitest";
import { relationLabel } from "./RelationsSection";

describe("relationLabel", () => {
  it.each([
    ["blocks", "outgoing", "blocks"],
    ["blocks", "incoming", "is blocked by"],
    ["duplicate", "outgoing", "duplicates"],
    ["duplicate", "incoming", "is duplicated by"],
    ["cloned", "outgoing", "cloned"],
    ["cloned", "incoming", "is cloned by"],
    ["related", "outgoing", "relates to"],
    ["related", "incoming", "relates to"],
  ] as const)("%s / %s は「%s」", (kind, direction, label) => {
    expect(relationLabel({ kind, direction })).toBe(label);
  });
});
