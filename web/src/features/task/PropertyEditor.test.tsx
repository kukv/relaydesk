import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { sampleMembers, sampleProperties, sampleServiceAccount } from "../../testing/samples";
import type { Property } from "../tasks/view";
import { PropertyEditor } from "./PropertyEditor";

const [priority] = sampleProperties;
const [high, middle, , onHold] = priority.options;
const multi: Property = { ...priority, id: "multi", name: "対象", type: "multi_select" };

afterEach(cleanup);

describe("PropertyEditor の複数選択", () => {
  it("今の値の削除された選択肢は、選んだ状態の「削除された選択肢」として出し、外せる。外した後は選び直せない", async () => {
    const onChange = vi.fn();
    render(
      <PropertyEditor property={multi} value={[onHold.id, high.id]} members={sampleMembers} onChange={onChange} />,
    );
    await userEvent.click(screen.getByRole("button", { name: "対象: 削除された選択肢、高" }));
    const list = screen.getByRole("listbox");
    const deleted = within(list).getByRole("option", { name: "削除された選択肢" });
    expect(deleted.getAttribute("aria-selected")).toBe("true");
    // 削除された選択肢の名前(保留)は候補に出ない
    expect(within(list).queryByRole("option", { name: onHold.name })).toBeNull();

    await userEvent.click(deleted);
    expect(onChange).toHaveBeenLastCalledWith([high.id]);
    expect(within(list).queryByRole("option", { name: "削除された選択肢" })).toBeNull();

    await userEvent.click(within(list).getByRole("option", { name: middle.name }));
    expect(onChange).toHaveBeenLastCalledWith([high.id, middle.id]);
  });

  it("削除された選択肢を値に持たないときは、削除された選択肢を候補に出さない", async () => {
    render(<PropertyEditor property={multi} value={[high.id]} members={sampleMembers} onChange={() => {}} />);
    await userEvent.click(screen.getByRole("button", { name: "対象: 高" }));
    const names = within(screen.getByRole("listbox"))
      .getAllByRole("option")
      .map((o) => o.textContent);
    expect(names).toEqual(["高", "中", "低"]);
  });
});

describe("PropertyEditor の人", () => {
  const person: Property = { ...priority, id: "person", name: "レビュー担当", type: "person", options: [] };
  const goneId = "00000000-0000-4000-8000-0000000009ff";

  it("ワークスペースを外れた人も今の値として選んだ状態で出し、外せる。外した後は候補に出ない", async () => {
    const onChange = vi.fn();
    const [hanako] = sampleMembers;
    render(
      <PropertyEditor
        property={person}
        value={[goneId, hanako.principal.id]}
        members={sampleMembers}
        onChange={onChange}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: `レビュー担当: 不明なメンバー、${hanako.displayName}` }));
    const list = screen.getByRole("listbox");
    const gone = within(list).getByRole("option", { name: "不明なメンバー" });
    expect(gone.getAttribute("aria-selected")).toBe("true");
    await userEvent.click(gone);
    expect(onChange).toHaveBeenLastCalledWith([hanako.principal.id]);
    expect(within(list).queryByRole("option", { name: "不明なメンバー" })).toBeNull();
  });

  it("サービスアカウントは候補に出さない。今の値に入っていれば名前で出し、外すことだけできる", async () => {
    const onChange = vi.fn();
    const [hanako] = sampleMembers;
    const members = [...sampleMembers, sampleServiceAccount];
    const { unmount } = render(<PropertyEditor property={person} value={null} members={members} onChange={onChange} />);
    await userEvent.click(screen.getByRole("button", { name: /レビュー担当/ }));
    expect(within(screen.getByRole("listbox")).queryByRole("option", { name: sampleServiceAccount.displayName })).toBeNull();
    unmount();

    render(
      <PropertyEditor
        property={person}
        value={[sampleServiceAccount.principal.id, hanako.principal.id]}
        members={members}
        onChange={onChange}
      />,
    );
    await userEvent.click(
      screen.getByRole("button", { name: `レビュー担当: ${sampleServiceAccount.displayName}、${hanako.displayName}` }),
    );
    const option = within(screen.getByRole("listbox")).getByRole("option", { name: sampleServiceAccount.displayName });
    await userEvent.click(option);
    expect(onChange).toHaveBeenLastCalledWith([hanako.principal.id]);
  });
});
