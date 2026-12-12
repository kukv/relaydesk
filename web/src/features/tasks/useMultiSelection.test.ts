import { act, renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { useMultiSelection } from "./useMultiSelection";

describe("useMultiSelection", () => {
  it("toggle で選択と解除ができる", () => {
    const { result } = renderHook(() => useMultiSelection(["a", "b", "c"]));
    act(() => result.current.toggle("a"));
    expect(result.current.selectedIds).toEqual(["a"]);
    expect(result.current.isSelected("a")).toBe(true);
    act(() => result.current.toggle("a"));
    expect(result.current.selectedIds).toEqual([]);
    expect(result.current.isSelected("a")).toBe(false);
  });

  it("setMany でまとめて選択・解除できる", () => {
    const { result } = renderHook(() => useMultiSelection(["a", "b", "c"]));
    act(() => result.current.setMany(["a", "b"], true));
    expect(result.current.selectedIds).toEqual(["a", "b"]);
    act(() => result.current.setMany(["a"], false));
    expect(result.current.selectedIds).toEqual(["b"]);
  });

  it("表示から消えた ID は selectedIds に含めない", () => {
    const { result, rerender } = renderHook(({ ids }) => useMultiSelection(ids), {
      initialProps: { ids: ["a", "b"] },
    });
    act(() => result.current.setMany(["a", "b"], true));
    rerender({ ids: ["a"] });
    expect(result.current.selectedIds).toEqual(["a"]);
  });

  it("一度見えなくなった ID は、また見えても選択に戻らない", () => {
    const { result, rerender } = renderHook(({ ids }) => useMultiSelection(ids), {
      initialProps: { ids: ["a", "b"] },
    });
    act(() => result.current.setMany(["a", "b"], true));
    rerender({ ids: ["a"] });
    rerender({ ids: ["a", "b"] });
    expect(result.current.selectedIds).toEqual(["a"]);
    expect(result.current.isSelected("b")).toBe(false);
  });

  it("visibleIds が重複しても selectedIds は重複しない", () => {
    const { result } = renderHook(() => useMultiSelection(["a", "a"]));
    act(() => result.current.toggle("a"));
    expect(result.current.selectedIds).toEqual(["a"]);
  });

  it("clear で空になる", () => {
    const { result } = renderHook(() => useMultiSelection(["a", "b"]));
    act(() => result.current.setMany(["a", "b"], true));
    act(() => result.current.clear());
    expect(result.current.selectedIds).toEqual([]);
  });
});
