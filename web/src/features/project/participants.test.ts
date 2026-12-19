import { describe, expect, it } from "vitest";
import { sampleMembers, sampleServiceAccount } from "../../testing/samples";
import { participantChoices } from "./participants";

describe("participantChoices", () => {
  it("サービスアカウントは候補に出さない(参加は自動修正の設定だけで変わる)", () => {
    const choices = participantChoices([], [...sampleMembers, sampleServiceAccount], []);
    expect(choices.map((p) => p.id)).toEqual(sampleMembers.map((m) => m.principal.id));
  });
});
