import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { components } from "../api/schema.gen";
import { Avatar } from "./Avatar";
import { AvatarStack } from "./AvatarStack";
import { Button } from "./Button";
import { Checkbox } from "./Checkbox";
import { FileField } from "./FileField";
import { IconButton } from "./IconButton";
import { LabelChip } from "./LabelChip";
import { Select } from "./Select";
import { SelectionBar } from "./SelectionBar";
import { StatusIcon } from "./StatusIcon";
import { CellButton, keyColumnWidth, Table, Td, Th } from "./Table";
import { TextField } from "./TextField";

type StatusCategory = components["schemas"]["StatusCategory"];

afterEach(cleanup);

describe("基本部品", () => {
  it("FileField の欄の名前は欄の名前だけで、「ファイルを選ぶ」を含めない。選んだファイルの名前を出す", () => {
    render(<FileField label="秘密鍵" />);
    const input = screen.getByLabelText<HTMLInputElement>("秘密鍵");
    // aria-labelledby はラベルの要素より優先されるので、名前は指した先の文だけになる
    const labelledBy = (input.getAttribute("aria-labelledby") ?? "").split(" ");
    expect(labelledBy.map((id) => document.getElementById(id)?.textContent).join(" ")).toBe("秘密鍵");
    expect(screen.getByText("選ばれていません")).toBeTruthy();
    fireEvent.change(input, { target: { files: [new File(["x"], "k.pem")] } });
    expect(screen.getByText("k.pem")).toBeTruthy();
  });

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

  it("LabelChip はラベルの色を点にだけ使い、名前を本文色で出す", () => {
    render(<LabelChip name="バグ" color="#dc2626" />);
    const chip = screen.getByText("バグ");
    expect(chip.className).toContain("text-ink");
    expect(chip.getAttribute("style")).toBeNull();
    expect((chip.querySelector("[aria-hidden]") as HTMLElement).style.backgroundColor).toBe("rgb(220, 38, 38)");
  });

  it("Table の Th は列の見出し、CellButton は受けた属性を button に付ける", () => {
    const onClick = vi.fn();
    render(
      <Table>
        <thead>
          <tr>
            <Th>ステータス</Th>
          </tr>
        </thead>
        <tbody>
          <tr>
            <Td>
              <CellButton aria-label="ステータス: 実装中" aria-haspopup="menu" onClick={onClick}>
                実装中
              </CellButton>
            </Td>
          </tr>
        </tbody>
      </Table>,
    );
    expect(screen.getByRole("columnheader", { name: "ステータス" })).toBeTruthy();
    const button = screen.getByRole("button", { name: "ステータス: 実装中" });
    expect(button.getAttribute("type")).toBe("button");
    expect(button.getAttribute("aria-haspopup")).toBe("menu");
    button.click();
    expect(onClick).toHaveBeenCalled();
  });

  it("StatusIcon は分類ごとに別の形(data-category)と分類名を持つ", () => {
    const cases: Array<[StatusCategory, string]> = [
      ["backlog", "Backlog"],
      ["not_started", "ToDo"],
      ["in_progress", "In Progress"],
      ["on_hold", "On Hold"],
      ["in_review", "In Review"],
      ["done", "Done"],
      ["canceled", "Cancel"],
    ];
    for (const [category, name] of cases) {
      render(<StatusIcon category={category} color="#2563EB" />);
      const icon = screen.getByRole("img", { name });
      expect(icon.getAttribute("data-category")).toBe(category);
      cleanup();
    }
  });

  it("StatusIcon の Backlog は点線、ToDo は実線の円", () => {
    const { container, rerender } = render(<StatusIcon category="backlog" color="#2563EB" />);
    expect(container.querySelector("circle[stroke-dasharray]")).not.toBeNull();
    rerender(<StatusIcon category="not_started" color="#2563EB" />);
    expect(container.querySelector("circle[stroke-dasharray]")).toBeNull();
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

  it("Select の長い選択肢は 1 行で省略し、全文を title に出す", () => {
    const long = "とても長い".repeat(10);
    const options = [
      { value: "long", label: long },
      { value: "short", label: "短い" },
    ];
    render(<Select label="選択肢" value="long" onValueChange={() => {}} options={options} />);
    const trigger = screen.getByRole("combobox", { name: "選択肢" });
    const valueEl = trigger.querySelector("span[title]") as HTMLElement;
    expect(valueEl.title).toBe(long);
    expect(valueEl.className).toContain("truncate");

    // Radix の Select は jsdom に無い API を使うので、テストの間だけ補う(終わったら元に戻す)
    const proto = window.HTMLElement.prototype as unknown as Record<string, unknown>;
    const shims = { hasPointerCapture: () => false, releasePointerCapture: () => {}, scrollIntoView: () => {} };
    const saved = Object.keys(shims).map((k) => [k, Object.getOwnPropertyDescriptor(proto, k)] as const);
    Object.assign(proto, shims);
    try {
      fireEvent.pointerDown(trigger, { button: 0, ctrlKey: false, pointerType: "mouse" });
      const option = screen.getByRole("option", { name: long });
      expect(option.title).toBe(long);
      const text = option.querySelector("span[class*='truncate']") as HTMLElement;
      expect(text.className).toContain("truncate");
      expect(text.textContent).toBe(long);
    } finally {
      for (const [k, d] of saved) {
        if (d) Object.defineProperty(proto, k, d);
        else delete proto[k];
      }
    }
  });

  it("Select の ReactNode の選択肢は text を title に出す(選択肢と選択中の表示の両方)", () => {
    const name = "とても長い名前".repeat(8);
    const options = [
      {
        value: "a",
        label: (
          <span className="flex min-w-0 items-center gap-2">
            <i aria-hidden="true" />
            <span className="truncate">{name}</span>
          </span>
        ),
        text: name,
      },
    ];
    render(<Select label="選択肢" value="a" onValueChange={() => {}} options={options} />);
    const trigger = screen.getByRole("combobox", { name: "選択肢" });
    expect((trigger.querySelector("span[title]") as HTMLElement).title).toBe(name);

    // Radix の Select は jsdom に無い API を使うので、テストの間だけ補う(終わったら元に戻す)
    const proto = window.HTMLElement.prototype as unknown as Record<string, unknown>;
    const shims = { hasPointerCapture: () => false, releasePointerCapture: () => {}, scrollIntoView: () => {} };
    const saved = Object.keys(shims).map((k) => [k, Object.getOwnPropertyDescriptor(proto, k)] as const);
    Object.assign(proto, shims);
    try {
      fireEvent.pointerDown(trigger, { button: 0, ctrlKey: false, pointerType: "mouse" });
      expect(screen.getByRole("option", { name }).title).toBe(name);
    } finally {
      for (const [k, d] of saved) {
        if (d) Object.defineProperty(proto, k, d);
        else delete proto[k];
      }
    }
  });

  it("TextField は変換確定の Enter(isComposing か keyCode 229)の既定の動作(フォームの送信)を止める", () => {
    const onKeyDown = vi.fn();
    render(
      <form>
        <TextField label="名前" onKeyDown={onKeyDown} />
      </form>,
    );
    const input = screen.getByRole("textbox", { name: "名前" });
    // fireEvent は preventDefault されたら false を返す
    expect(fireEvent.keyDown(input, { key: "Enter", isComposing: true })).toBe(false);
    expect(fireEvent.keyDown(input, { key: "Enter", keyCode: 229 })).toBe(false);
    expect(fireEvent.keyDown(input, { key: "Enter" })).toBe(true);
    // 受けた onKeyDown も呼ぶ
    expect(onKeyDown).toHaveBeenCalledTimes(3);
  });

  it("Checkbox の checked=\"indeterminate\" は aria-checked=mixed で、押すと true を返す", () => {
    const onCheckedChange = vi.fn();
    render(<Checkbox label="すべて選ぶ" checked="indeterminate" onCheckedChange={onCheckedChange} />);
    const box = screen.getByRole("checkbox", { name: "すべて選ぶ" });
    expect(box.getAttribute("aria-checked")).toBe("mixed");
    fireEvent.click(box);
    expect(onCheckedChange).toHaveBeenCalledWith(true);
  });

  it("SelectionBar は件数と操作を出し、「選択を解除」で onClear を呼ぶ", () => {
    const onClear = vi.fn();
    render(
      <SelectionBar count={3} onClear={onClear}>
        <button type="button">完了にする</button>
      </SelectionBar>,
    );
    const bar = screen.getByRole("toolbar", { name: "選択したタスクの操作" });
    expect(bar.textContent).toContain("3 件選択中");
    expect(screen.getByRole("button", { name: "完了にする" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "選択を解除" }));
    expect(onClear).toHaveBeenCalledTimes(1);
  });

  it("keyColumnWidth は最長のキーに余白を足す", () => {
    expect(keyColumnWidth(["AB-1", "ABCDEFGHIJ-12345"])).toBe(16 * 10 + 24);
    expect(keyColumnWidth([])).toBe(6 * 10 + 24);
    expect(keyColumnWidth(["AB-1"], 14)).toBe(6 * 10 + 24 + 14);
  });
});
