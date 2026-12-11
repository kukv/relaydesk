import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { isOverlayOpen } from "../app/shortcuts";
import { Button } from "./Button";
import { Dialog } from "./Dialog";
import { Menu } from "./Menu";
import { Picker } from "./Picker";
import { Popover } from "./Popover";
import { Toast } from "./Toast";

afterEach(cleanup);

type Person = { id: string; name: string };
const people: Person[] = [
  { id: "u1", name: "田中" },
  { id: "u2", name: "佐藤" },
  { id: "u3", name: "田村" },
];

function PersonPicker({
  multiple,
  onChange,
}: {
  multiple?: boolean;
  onChange: (keys: string[]) => void;
}) {
  const [selected, setSelected] = useState<string[]>([]);
  return (
    <Picker
      items={people}
      getKey={(p) => p.id}
      getLabel={(p) => p.name}
      selected={selected}
      multiple={multiple}
      onChange={(keys) => {
        setSelected(keys);
        onChange(keys);
      }}
      placeholder="担当者を探す"
    />
  );
}

describe("Picker", () => {
  it("「田」と打つと候補が絞られ、↓ Enter で選んだキーが onChange に渡る", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(<PersonPicker onChange={onChange} />);
    await user.type(screen.getByRole("combobox", { name: "担当者を探す" }), "田");
    expect(screen.getAllByRole("option").map((o) => o.textContent)).toEqual(["田中", "田村"]);
    // 絞った直後は先頭が選択候補。↓ で次の「田村」へ
    await user.keyboard("{ArrowDown}{Enter}");
    expect(onChange).toHaveBeenCalledTimes(1);
    expect(onChange).toHaveBeenLastCalledWith(["u3"]);
  });

  it("↓ で動かした候補を見える位置までスクロールする(8 行を超える一覧)", async () => {
    const user = userEvent.setup();
    const scrolled: Element[] = [];
    const original = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function (this: Element) {
      scrolled.push(this);
    };
    try {
      render(<PersonPicker onChange={() => {}} />);
      await user.click(screen.getByRole("combobox"));
      await user.keyboard("{ArrowDown}");
      expect(scrolled.at(-1)).toBe(screen.getByRole("option", { name: "佐藤" }));
    } finally {
      Element.prototype.scrollIntoView = original;
    }
  });

  it("multiple なら 2 つ選べる", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(<PersonPicker multiple onChange={onChange} />);
    await user.click(screen.getByRole("combobox"));
    await user.keyboard("{Enter}{ArrowDown}{Enter}");
    expect(onChange).toHaveBeenLastCalledWith(["u1", "u2"]);
    expect(
      screen.getAllByRole("option").map((o) => o.getAttribute("aria-selected")),
    ).toEqual(["true", "true", "false"]);
  });

  it("IME の変換中の Enter では選ばれない", async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(<PersonPicker onChange={onChange} />);
    const input = screen.getByRole("combobox");
    await user.type(input, "田");
    fireEvent.keyDown(input, { key: "Enter", isComposing: true });
    expect(onChange).not.toHaveBeenCalled();
  });
});

describe("重なる部品", () => {
  it("Dialog は title を名前に持ち、開いている間は isOverlayOpen が真", () => {
    expect(isOverlayOpen()).toBe(false);
    render(
      <Dialog open onOpenChange={() => {}} title="新規タスク">
        中身
      </Dialog>,
    );
    expect(screen.getByRole("dialog", { name: "新規タスク" })).toBeTruthy();
    expect(isOverlayOpen()).toBe(true);
  });

  it("Menu は項目の右にショートカットを出し、選ぶと onSelect が呼ばれる。開いている間は isOverlayOpen が真", async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    render(
      <Menu
        trigger={<Button variant="secondary">操作</Button>}
        items={[
          { label: "ステータスを変える", shortcut: "S", onSelect },
          "separator",
          { label: "削除", onSelect: () => {}, danger: true },
        ]}
      />,
    );
    await user.click(screen.getByRole("button", { name: "操作" }));
    const item = await screen.findByRole("menuitem", { name: /ステータスを変える/ });
    expect(item.querySelector("kbd")?.textContent).toBe("S");
    expect(isOverlayOpen()).toBe(true);
    await user.click(item);
    expect(onSelect).toHaveBeenCalledTimes(1);
    expect(isOverlayOpen()).toBe(false);
  });

  it("Popover は開いている間 isOverlayOpen が真", async () => {
    const user = userEvent.setup();
    render(
      <Popover label="担当者" trigger={<Button variant="secondary">担当者</Button>}>
        <p>中身</p>
      </Popover>,
    );
    await user.click(screen.getByRole("button", { name: "担当者" }));
    await screen.findByText("中身");
    expect(isOverlayOpen()).toBe(true);
  });

  it("Toast の「元に戻す」を押すと onAction が呼ばれる", async () => {
    const user = userEvent.setup();
    const onAction = vi.fn();
    render(
      <Toast
        message="TM-42 を「完了」にしました"
        action={{ label: "元に戻す", onAction }}
        onClose={() => {}}
      />,
    );
    await user.click(screen.getByRole("button", { name: "元に戻す" }));
    expect(onAction).toHaveBeenCalledTimes(1);
  });
});
