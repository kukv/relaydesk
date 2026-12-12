import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { PullRequestBadge, pullRequestTone } from "./PullRequestBadge";

const counts = (open: number, draft: number, merged: number, closed: number) => ({ open, draft, merged, closed });

afterEach(() => {
  cleanup();
});

describe("pullRequestTone", () => {
  it.each([
    ["オープンがあれば緑", counts(1, 1, 1, 1), "open"],
    ["オープンが無くドラフトがあれば灰", counts(0, 2, 1, 1), "draft"],
    ["オープン・ドラフトが無くマージ済みがあれば紫", counts(0, 0, 1, 3), "merged"],
    ["クローズだけなら赤", counts(0, 0, 0, 2), "closed"],
    ["0 件なら出さない", counts(0, 0, 0, 0), null],
  ] as const)("%s", (_, c, want) => {
    expect(pullRequestTone(c)).toBe(want);
  });
});

describe("PullRequestBadge", () => {
  it("PR の数(すべての状態の合計)を出す", () => {
    render(<PullRequestBadge counts={counts(1, 0, 2, 1)} />);
    expect(screen.getByText("4")).toBeTruthy();
    // 読み上げでは、印の色の状態(オープン)も名前で出す
    expect(screen.getByText("プルリクエスト(オープン)", { exact: false })).toBeTruthy();
  });

  it("数が 0 なら何も出さない", () => {
    const { container } = render(<PullRequestBadge counts={counts(0, 0, 0, 0)} />);
    expect(container.textContent).toBe("");
  });
});
