import { describe, expect, it } from "vitest";
import { sampleMembers, sampleServiceAccount, sampleTeams } from "../../testing/samples";
import { assigneeChoices } from "./assignees";

describe("assigneeChoices", () => {
  it("サービスアカウントと Viewer を除き、人・エージェント → チームの順に並べる", () => {
    const keys = assigneeChoices([...sampleMembers, sampleServiceAccount], sampleTeams).map((c) => c.key);
    const [hanako, ichiro] = sampleMembers;
    expect(keys).toEqual([hanako.principal.id, ichiro.principal.id, ...sampleTeams.map((t) => t.id)]);
  });
});
