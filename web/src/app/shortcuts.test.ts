import { cleanup, fireEvent, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useShortcut } from "./shortcuts";

afterEach(() => {
  cleanup();
  document.body.innerHTML = "";
});

function appendInput(): HTMLInputElement {
  const input = document.createElement("input");
  document.body.append(input);
  input.focus();
  return input;
}

// Radix の重なる部品が開いているときの印(role + data-state="open")だけを置く。
// Select の内容は role="listbox"(@radix-ui/react-select の SelectContentImpl)
function appendOpen(role: "dialog" | "listbox"): void {
  const el = document.createElement("div");
  el.setAttribute("role", role);
  el.setAttribute("data-state", "open");
  document.body.append(el);
}

describe("useShortcut", () => {
  it("c を押すと 1 回呼ばれる", () => {
    const handler = vi.fn();
    renderHook(() => useShortcut("c", handler));
    fireEvent.keyDown(document.body, { key: "c" });
    expect(handler).toHaveBeenCalledTimes(1);
  });

  it("Caps Lock・Shift で大文字になっても英字のキーは呼ばれる(Enter などの名前は変えない)", () => {
    const handler = vi.fn();
    const enter = vi.fn();
    renderHook(() => {
      useShortcut("c", handler);
      useShortcut("Enter", enter);
    });
    fireEvent.keyDown(document.body, { key: "C" });
    fireEvent.keyDown(document.body, { key: "C", shiftKey: true });
    expect(handler).toHaveBeenCalledTimes(2);
    fireEvent.keyDown(document.body, { key: "ENTER" });
    expect(enter).not.toHaveBeenCalled();
  });

  it("⌘・Ctrl・Alt と一緒に押したときは呼ばれない(⌘C のコピーで新規タスクを開かない)", () => {
    const handler = vi.fn();
    renderHook(() => useShortcut("c", handler));
    fireEvent.keyDown(document.body, { key: "c", metaKey: true });
    fireEvent.keyDown(document.body, { key: "c", ctrlKey: true });
    fireEvent.keyDown(document.body, { key: "c", altKey: true });
    expect(handler).not.toHaveBeenCalled();
  });

  it("input にフォーカス中は呼ばれない", () => {
    const handler = vi.fn();
    renderHook(() => useShortcut("c", handler));
    fireEvent.keyDown(appendInput(), { key: "c" });
    expect(handler).not.toHaveBeenCalled();
  });

  it("contenteditable の中では呼ばれない", () => {
    const handler = vi.fn();
    renderHook(() => useShortcut("c", handler));
    const editor = document.createElement("div");
    editor.setAttribute("contenteditable", "true");
    const inner = document.createElement("p");
    editor.append(inner);
    document.body.append(editor);
    fireEvent.keyDown(inner, { key: "c" });
    expect(handler).not.toHaveBeenCalled();
  });

  it("IME の変換中(isComposing)のイベントでは Escape も含めて呼ばれない", () => {
    const c = vi.fn();
    const esc = vi.fn();
    renderHook(() => {
      useShortcut("c", c);
      useShortcut("Escape", esc);
    });
    fireEvent.keyDown(document.body, { key: "c", isComposing: true });
    fireEvent.keyDown(document.body, { key: "Escape", isComposing: true });
    expect(c).not.toHaveBeenCalled();
    expect(esc).not.toHaveBeenCalled();
  });

  it("ダイアログが開いている間は呼ばれず、Escape は通る", () => {
    const c = vi.fn();
    const esc = vi.fn();
    renderHook(() => {
      useShortcut("c", c);
      useShortcut("Escape", esc);
    });
    appendOpen("dialog");
    fireEvent.keyDown(document.body, { key: "c" });
    fireEvent.keyDown(document.body, { key: "Escape" });
    expect(c).not.toHaveBeenCalled();
    expect(esc).toHaveBeenCalledTimes(1);
  });

  it("開いた listbox(Select の内容)がある間は呼ばれない", () => {
    const handler = vi.fn();
    renderHook(() => useShortcut("c", handler));
    appendOpen("listbox");
    fireEvent.keyDown(document.body, { key: "c" });
    expect(handler).not.toHaveBeenCalled();
  });

  it("Escape は input の中でも既定で呼ばれる", () => {
    const handler = vi.fn();
    renderHook(() => useShortcut("Escape", handler));
    fireEvent.keyDown(appendInput(), { key: "Escape" });
    expect(handler).toHaveBeenCalledTimes(1);
  });

  it("Escape 以外は allowInInput のときだけ input の中でも呼ばれる", () => {
    const plain = vi.fn();
    const allowed = vi.fn();
    renderHook(() => {
      useShortcut("Enter", plain);
      useShortcut("Enter", allowed, { allowInInput: true });
    });
    fireEvent.keyDown(appendInput(), { key: "Enter" });
    expect(plain).not.toHaveBeenCalled();
    expect(allowed).toHaveBeenCalledTimes(1);
  });

  it("先に preventDefault されたイベント(Radix が Esc でダイアログを閉じた等)では呼ばれない", () => {
    const handler = vi.fn();
    renderHook(() => useShortcut("Escape", handler));
    const target = document.createElement("div");
    target.addEventListener("keydown", (e) => e.preventDefault());
    document.body.append(target);
    fireEvent.keyDown(target, { key: "Escape" });
    expect(handler).not.toHaveBeenCalled();
  });

  it("外したら呼ばれない", () => {
    const handler = vi.fn();
    const { unmount } = renderHook(() => useShortcut("c", handler));
    unmount();
    fireEvent.keyDown(document.body, { key: "c" });
    expect(handler).not.toHaveBeenCalled();
  });
});
