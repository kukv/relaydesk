import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { AgentOptionRow } from "./agentOptions";
import { AgentOptionsPanel } from "./AgentOptionsPanel";

const base: AgentOptionRow = {
  agentId: "00000000-0000-4000-8000-0000000000e1",
  name: "coder",
  model: "claude-opus-5-5",
  effort: "high",
  mode: "edit",
  locked: false,
  loading: false,
  changed: false,
};

afterEach(cleanup);

describe("AgentOptionsPanel", () => {
  it("行が無ければ何も出さない", () => {
    const { container } = render(<AgentOptionsPanel rows={[]} onChange={() => {}} onReset={() => {}} />);
    expect(container.textContent).toBe("");
  });

  it("変えた行には「変更」と「既定に戻す」を出し、押すとその行を戻す", async () => {
    const onReset = vi.fn();
    render(<AgentOptionsPanel rows={[{ ...base, effort: "low", changed: true }]} onChange={() => {}} onReset={onReset} />);
    const row = screen.getByRole("group", { name: "@coder の設定" });
    expect(within(row).getByText("変更")).toBeTruthy();
    await userEvent.setup().click(within(row).getByRole("button", { name: "既定に戻す" }));
    expect(onReset).toHaveBeenCalledWith(base.agentId);
  });

  it("実行中の行は選べず、理由を添え、「既定に戻す」を出さない", () => {
    render(<AgentOptionsPanel rows={[{ ...base, locked: true }]} onChange={() => {}} onReset={() => {}} />);
    const row = screen.getByRole("group", { name: "@coder の設定" });
    for (const name of ["モデル", "effort", "モード"]) {
      // 理由は選べない欄の説明として読み上げる
      const select = within(row).getByRole("combobox", { name, description: "実行中のため変えられない" });
      expect((select as HTMLButtonElement).disabled).toBe(true);
    }
    expect(within(row).queryByRole("button", { name: "既定に戻す" })).toBeNull();
  });

  it("モードが「レビュー」の行には、レビューの説明を出す", () => {
    render(<AgentOptionsPanel rows={[{ ...base, mode: "review" }]} onChange={() => {}} onReset={() => {}} />);
    const row = screen.getByRole("group", { name: "@coder の設定" });
    expect(
      within(row).getByText("レビュー: エージェントがこのタスクで出した PR を読み、GitHub に指摘を書く。コードは変えない。"),
    ).toBeTruthy();
  });
});
