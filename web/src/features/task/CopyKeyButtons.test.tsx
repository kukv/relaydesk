import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { clearNotice, useNotice } from "../../app/notice";
import { branchName } from "./branchName";
import { CopyKeyButtons } from "./CopyKeyButtons";

function NoticeProbe() {
  return <p data-testid="notice">{useNotice()?.message}</p>;
}

function setup(writeText: (text: string) => Promise<void>) {
  const user = userEvent.setup();
  // userEvent.setup() が差し込む clipboard を、観測できる関数に置き換える
  Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
  render(
    <>
      <CopyKeyButtons taskKey="MDPJ-20" title="Login screen rewrite" />
      <NoticeProbe />
    </>,
  );
  return user;
}

afterEach(() => {
  cleanup();
  clearNotice();
});

describe("CopyKeyButtons", () => {
  it("キーをコピーして通知する", async () => {
    const writeText = vi.fn(() => Promise.resolve());
    const user = setup(writeText);
    await user.click(screen.getByRole("button", { name: "キーをコピー" }));
    expect(writeText).toHaveBeenCalledWith("MDPJ-20");
    expect(await screen.findByText("コピーしました")).toBeTruthy();
  });

  it("ブランチ名をコピーして通知する", async () => {
    const writeText = vi.fn(() => Promise.resolve());
    const user = setup(writeText);
    await user.click(screen.getByRole("button", { name: "ブランチ名をコピー" }));
    expect(writeText).toHaveBeenCalledWith(branchName("MDPJ-20", "Login screen rewrite"));
    expect(await screen.findByText("コピーしました")).toBeTruthy();
  });

  it("コピーに失敗したら通知する", async () => {
    const user = setup(() => Promise.reject(new Error("denied")));
    await user.click(screen.getByRole("button", { name: "キーをコピー" }));
    expect(await screen.findByText("コピーできませんでした")).toBeTruthy();
  });

  it("clipboard が無い(安全でない接続など)ときも落ちず、失敗を通知する", async () => {
    const user = setup(() => Promise.resolve());
    Object.defineProperty(navigator, "clipboard", { value: undefined, configurable: true });
    await user.click(screen.getByRole("button", { name: "ブランチ名をコピー" }));
    expect(await screen.findByText("コピーできませんでした")).toBeTruthy();
  });
});
