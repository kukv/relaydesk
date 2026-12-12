import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { ColorChoices } from "./ColorChoices";

describe("ColorChoices", () => {
  afterEach(cleanup);

  it("小文字の既定色でも 16 色の中で選ばれていて「今の色」が出ない", () => {
    render(<ColorChoices value="#9ca3af" onChange={() => {}} />);
    expect(screen.getAllByRole("radio")).toHaveLength(16);
    expect(screen.queryByRole("radio", { name: "今の色" })).toBeNull();
    expect((screen.getByRole("radio", { name: "グレー" }) as HTMLInputElement).checked).toBe(true);
  });

  it("16 色に無い色は「今の色」を先頭に足す", () => {
    render(<ColorChoices value="#123456" onChange={() => {}} />);
    expect(screen.getAllByRole("radio")).toHaveLength(17);
    expect((screen.getByRole("radio", { name: "今の色" }) as HTMLInputElement).checked).toBe(true);
  });
});
