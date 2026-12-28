import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { isOverlayOpen } from "../app/shortcuts";
import { Button } from "./Button";
import { Dialog } from "./Dialog";
import { Menu } from "./Menu";
import { Picker } from "./Picker";
import { Popover } from "./Popover";
import { Tabs } from "./Tabs";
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

describe("Dialog", () => {
  it("並べ替えのつまみを掴んでいる間の Esc では閉じない(並べ替えだけをやめる)", async () => {
    const onOpenChange = vi.fn();
    render(
      <Dialog open onOpenChange={onOpenChange} title="編集">
        <button type="button" aria-roledescription="sortable" aria-pressed="true">
          つまみ
        </button>
      </Dialog>,
    );
    screen.getByRole("button", { name: "つまみ" }).focus();
    await userEvent.keyboard("{Escape}");
    expect(onOpenChange).not.toHaveBeenCalled();
    // 掴んでいなければ閉じる
    screen.getByRole("button", { name: "つまみ" }).setAttribute("aria-pressed", "false");
    await userEvent.keyboard("{Escape}");
    expect(onOpenChange).toHaveBeenCalledWith(false);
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

  it("Dialog は IME の変換中の Escape では閉じず、通常の Escape で閉じる", async () => {
    const user = userEvent.setup();
    function Opened() {
      const [open, setOpen] = useState(true);
      return (
        <Dialog open={open} onOpenChange={setOpen} title="新規タスク">
          <input aria-label="タイトル" />
        </Dialog>
      );
    }
    render(<Opened />);
    const input = screen.getByRole("textbox", { name: "タイトル" });
    input.focus();
    fireEvent.keyDown(input, { key: "Escape", isComposing: true });
    fireEvent.keyDown(input, { key: "Escape", keyCode: 229 });
    expect(screen.queryByRole("dialog")).not.toBeNull();
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("Popover と Menu も IME の変換中の Escape では閉じない", async () => {
    const user = userEvent.setup();
    render(
      <>
        <Popover label="担当者" trigger={<Button variant="secondary">担当者</Button>}>
          <input aria-label="探す" />
        </Popover>
      </>,
    );
    await user.click(screen.getByRole("button", { name: "担当者" }));
    fireEvent.keyDown(await screen.findByRole("dialog"), { key: "Escape", isComposing: true });
    expect(screen.queryByRole("dialog")).not.toBeNull();
    cleanup();

    render(
      <Menu trigger={<Button variant="secondary">操作</Button>} items={[{ label: "削除", onSelect: () => {} }]} />,
    );
    await user.click(screen.getByRole("button", { name: "操作" }));
    fireEvent.keyDown(await screen.findByRole("menu"), { key: "Escape", isComposing: true });
    expect(screen.queryByRole("menu")).not.toBeNull();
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

  describe.each([
    ["Radix が開閉を持つ", false],
    ["画面が開閉を持つ", true],
  ])("Menu の 2 段目(%s)", (_, controlled) => {
    function TwoLevel({ onSelect }: { onSelect: (label: string) => void }) {
      const [open, setOpen] = useState(false);
      return (
        <Menu
          {...(controlled && { open, onOpenChange: setOpen })}
          trigger={<Button variant="secondary">操作</Button>}
          items={[
            { label: "複製", onSelect: () => onSelect("複製") },
            {
              label: "関連を追加",
              items: ["ブロックしている", "関連", "重複元"].map((label) => ({ label, onSelect: () => onSelect(label) })),
            },
          ]}
        />
      );
    }
    const labels = () => screen.getAllByRole("menuitem").map((i) => i.textContent);

    it("キーボードで開くと同じ枠の中身が替わって先頭にフォーカスし、↑↓ Enter で選べる", async () => {
      const user = userEvent.setup();
      const onSelect = vi.fn();
      render(<TwoLevel onSelect={onSelect} />);
      screen.getByRole("button", { name: "操作" }).focus();
      await user.keyboard("{Enter}{ArrowDown}{Enter}");
      expect(screen.getAllByRole("menu")).toHaveLength(1);
      expect(labels()).toEqual(["ブロックしている", "関連", "重複元"]);
      expect(document.activeElement?.textContent).toBe("ブロックしている");
      expect(onSelect).not.toHaveBeenCalled();
      await user.keyboard("{ArrowDown}{ArrowDown}{ArrowUp}");
      await waitFor(() => expect(document.activeElement?.textContent).toBe("関連"));
      await user.keyboard("{Enter}");
      expect(onSelect.mock.calls).toEqual([["関連"]]);
      expect(screen.queryByRole("menu")).toBeNull();
    });

    it("2 段目で Esc を押すと閉じてボタンに戻り、開き直すと 1 段目が出る", async () => {
      const user = userEvent.setup();
      render(<TwoLevel onSelect={() => {}} />);
      const trigger = screen.getByRole("button", { name: "操作" });
      await user.click(trigger);
      await user.click(await screen.findByRole("menuitem", { name: "関連を追加" }));
      expect(labels()).toEqual(["ブロックしている", "関連", "重複元"]);
      await user.keyboard("{Escape}");
      expect(screen.queryByRole("menu")).toBeNull();
      await waitFor(() => expect(document.activeElement).toBe(trigger));
      await user.click(trigger);
      await screen.findByRole("menu");
      expect(labels()).toEqual(["複製", "関連を追加"]);
    });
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

  it("Tabs は普通のクリックで onSelect を呼んで既定の遷移を止め、⌘クリックでは呼ばない", () => {
    const onSelect = vi.fn();
    render(
      <Tabs
        value="overview"
        onSelect={onSelect}
        items={[
          { value: "overview", label: "概要", href: "#overview" },
          { value: "tasks", label: "タスク", href: "#tasks" },
        ]}
      />,
    );
    const tab = screen.getByRole("link", { name: "タスク" });
    // fireEvent は preventDefault されたら false を返す
    expect(fireEvent.click(tab)).toBe(false);
    expect(onSelect).toHaveBeenCalledWith("tasks");
    onSelect.mockClear();
    expect(fireEvent.click(tab, { metaKey: true })).toBe(true);
    expect(onSelect).not.toHaveBeenCalled();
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
