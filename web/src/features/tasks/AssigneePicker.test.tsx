import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { sampleMembers, sampleTeams } from "../../testing/samples";
import { AssigneePicker } from "./AssigneePicker";

afterEach(cleanup);

const [hanako, , misaki] = sampleMembers;

describe("AssigneePicker", () => {
  it("ワークスペースを外れた担当者も今の値として選んだ状態で出し、外せる。外した後は候補に出ない", async () => {
    const onChange = vi.fn();
    const gone = { kind: "user" as const, id: "00000000-0000-4000-8000-0000000009ff" };
    render(
      <AssigneePicker
        initial={[gone, { kind: "user", id: hanako.principal.id }]}
        members={sampleMembers}
        teams={sampleTeams}
        onChange={onChange}
      />,
    );
    const list = screen.getByRole("listbox");
    const option = within(list).getByRole("option", { name: "不明な担当者" });
    expect(option.getAttribute("aria-selected")).toBe("true");
    // Viewer は割り当てられないので候補に出さない
    expect(within(list).queryByRole("option", { name: misaki.displayName })).toBeNull();

    await userEvent.click(option);
    expect(onChange).toHaveBeenLastCalledWith([{ kind: "user", id: hanako.principal.id }]);
    expect(within(list).queryByRole("option", { name: "不明な担当者" })).toBeNull();
  });
});
