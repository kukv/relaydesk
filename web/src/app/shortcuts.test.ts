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

// Radix のダイアログが開いているときの印(role="dialog" + data-state="open")だけを置く
function appendOpenDialog(): void {
  const dialog = document.createElement("div");
  dialog.setAttribute("role", "dialog");
  dialog.setAttribute("data-state", "open");
  document.body.append(dialog);
}

describe("useShortcut", () => {
  it("c を押すと 1 回呼ばれる", () => {
    const handler = vi.fn();
    renderHook(() => useShortcut("c", handler));
    fireEvent.keyDown(document.body, { key: "c" });
    expect(handler).toHaveBeenCalledTimes(1);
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
    appendOpenDialog();
    fireEvent.keyDown(document.body, { key: "c" });
    fireEvent.keyDown(document.body, { key: "Escape" });
    expect(c).not.toHaveBeenCalled();
    expect(esc).toHaveBeenCalledTimes(1);
  });

  it("input の中の Escape は、allowInInput が無ければ呼ばれず、あれば呼ばれる", () => {
    const plain = vi.fn();
    const allowed = vi.fn();
    renderHook(() => {
      useShortcut("Escape", plain);
      useShortcut("Escape", allowed, { allowInInput: true });
    });
    fireEvent.keyDown(appendInput(), { key: "Escape" });
    expect(plain).not.toHaveBeenCalled();
    expect(allowed).toHaveBeenCalledTimes(1);
  });

  it("外したら呼ばれない", () => {
    const handler = vi.fn();
    const { unmount } = renderHook(() => useShortcut("c", handler));
    unmount();
    fireEvent.keyDown(document.body, { key: "c" });
    expect(handler).not.toHaveBeenCalled();
  });
});
