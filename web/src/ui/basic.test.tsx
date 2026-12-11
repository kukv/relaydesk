import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { components } from "../api/schema.gen";
import { Avatar } from "./Avatar";
import { AvatarStack } from "./AvatarStack";
import { Button } from "./Button";
import { IconButton } from "./IconButton";
import { Select } from "./Select";
import { StatusIcon } from "./StatusIcon";

type StatusCategory = components["schemas"]["StatusCategory"];

afterEach(cleanup);

describe("基本部品", () => {
  it("Button の loading は disabled + aria-busy で、名前は変わらない", () => {
    render(<Button variant="primary" loading>保存</Button>);
    const button = screen.getByRole("button", { name: "保存" }) as HTMLButtonElement;
    expect(button.disabled).toBe(true);
    expect(button.getAttribute("aria-busy")).toBe("true");
  });

  it("IconButton は label を aria-label に持つ", () => {
    render(<IconButton label="閉じる" icon={<svg />} />);
    expect(screen.getByRole("button", { name: "閉じる" })).toBeTruthy();
  });

  it("StatusIcon は分類ごとに別の形(data-category)と分類名を持つ", () => {
    const cases: Array<[StatusCategory, string]> = [
      ["not_started", "未着手"],
      ["in_progress", "進行中"],
      ["in_review", "レビュー"],
      ["done", "完了"],
      ["canceled", "キャンセル"],
    ];
    for (const [category, name] of cases) {
      render(<StatusIcon category={category} color="#2563EB" />);
      const icon = screen.getByRole("img", { name });
      expect(icon.getAttribute("data-category")).toBe(category);
      cleanup();
    }
  });

  it("Avatar の agent は「AI」を出す", () => {
    render(<Avatar kind="agent" name="coder" />);
    expect(screen.getByText("AI")).toBeTruthy();
  });

  it("AvatarStack は max を超えた分を +N で出す", () => {
    const items = ["田中", "佐藤", "鈴木", "高橋", "伊藤"].map((name) => ({
      kind: "user" as const,
      name,
    }));
    render(<AvatarStack items={items} max={3} />);
    expect(screen.getByText("+2")).toBeTruthy();
    expect(screen.getByText("田")).toBeTruthy();
    expect(screen.queryByText("高")).toBeNull();
  });

  it("Select は値が無い(undefined)ときも制御され、選んだ後に undefined で選択を消せる", () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const error = vi.spyOn(console, "error").mockImplementation(() => {});
    const options = [{ value: "m1", label: "M1 基盤" }];
    const props = { label: "マイルストーン", onValueChange: () => {}, options, placeholder: "選んでください" };
    const { rerender } = render(<Select {...props} value={undefined} />);
    rerender(<Select {...props} value="m1" />);
    expect(screen.getByRole("combobox", { name: "マイルストーン" }).textContent).toContain("M1 基盤");
    rerender(<Select {...props} value={undefined} />);
    expect(screen.getByRole("combobox", { name: "マイルストーン" }).textContent).toContain("選んでください");
    expect([...warn.mock.calls, ...error.mock.calls].flat().join("\n")).not.toMatch(/uncontrolled/);
    warn.mockRestore();
    error.mockRestore();
  });
});
