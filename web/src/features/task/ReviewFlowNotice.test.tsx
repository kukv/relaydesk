import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import type { components } from "../../api/schema.gen";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { clearNotice, useNotice } from "../../app/notice";
import { fakeApi, type FakeRoutes } from "../../testing/fakeApi";
import { sampleWorkspace } from "../../testing/samples";
import { ReviewFlowNotice } from "./ReviewFlowNotice";

type Flow = components["schemas"]["AgentReviewFlow"];

const ws = sampleWorkspace.id;
const cancelPath = "/api/workspaces/{workspaceId}/agent-review-flows/{flowId}/cancel";

const flow: Flow = { id: "f1", phase: "waiting_ci", round: 1, manual: false, pullRequests: [] };
const pr = (over: Partial<Flow["pullRequests"][number]> = {}): Flow["pullRequests"][number] => ({
  repository: "your-org/web",
  number: 12,
  url: "https://github.com/your-org/web/pull/12",
  mustFix: 0,
  optional: 0,
  ...over,
});

function Notice() {
  return <p data-testid="notice">{useNotice()?.message}</p>;
}

function setup(flows: Flow[], opts: { canEdit?: boolean; routes?: FakeRoutes; maxLines?: number } = {}) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const invalidate = vi.spyOn(client, "invalidateQueries");
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  const { container } = render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(opts.routes ?? {})} auth={auth}>
        <ReviewFlowNotice
          workspaceId={ws}
          taskId="t1"
          flows={flows}
          canEdit={opts.canEdit ?? true}
          maxLines={opts.maxLines}
        />
        <Notice />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  return { invalidate, container };
}

afterEach(() => {
  cleanup();
  clearNotice();
});

describe("ReviewFlowNotice の待っている流れ", () => {
  it.each([
    ["waiting_ci", "CI が通ったらレビューします"],
    ["waiting_review", "レビューの順番を待っています"],
    ["waiting_fix", "修正の順番を待っています"],
  ] as const)("%s は「%s」と「やめる」を出す", (phase, text) => {
    setup([{ ...flow, phase }]);
    expect(screen.getByText(text)).toBeTruthy();
    expect(screen.getByRole("button", { name: "やめる" })).toBeTruthy();
  });

  it("編集できない人には「やめる」を出さない", () => {
    setup([flow], { canEdit: false });
    expect(screen.getByText("CI が通ったらレビューします")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "やめる" })).toBeNull();
  });

  it("reviewing・fixing(札が出ている)は何も出さない", () => {
    const { container } = setup([{ ...flow, phase: "reviewing" }]);
    expect(container.textContent).toBe("");
    cleanup();
    const second = setup([{ ...flow, phase: "fixing" }]);
    expect(second.container.textContent).toBe("");
  });

  it("「やめる」で中止の API を呼び、流れと run を取り直す", async () => {
    const post = vi.fn(() => ({}));
    const { invalidate } = setup([flow], { routes: { POST: { [cancelPath]: post } } });
    await userEvent.setup().click(screen.getByRole("button", { name: "やめる" }));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect(post).toHaveBeenCalledWith({ params: { path: { workspaceId: ws, flowId: "f1" } } });
    await waitFor(() => {
      const keys = invalidate.mock.calls.map((c) => (c[0] as { queryKey: unknown[] }).queryKey);
      expect(keys).toContainEqual(["agentReviewFlows", ws, "t1"]);
      expect(keys).toContainEqual(["agentRuns", ws, "t1"]);
    });
  });

  it("すでに進んでいた(409)ときは通知で知らせる", async () => {
    const post = vi.fn(() => Promise.reject(new ApiError(409, "conflict", "x")));
    setup([flow], { routes: { POST: { [cancelPath]: post } } });
    await userEvent.setup().click(screen.getByRole("button", { name: "やめる" }));
    await waitFor(() => expect(screen.getByTestId("notice").textContent).toBe("この流れはすでに進んでいます"));
  });
});

describe("ReviewFlowNotice の終わった流れ", () => {
  const ended = (endReason: Flow["endReason"], pullRequests: Flow["pullRequests"], round = 1): Flow => ({
    ...flow,
    phase: "ended",
    endReason,
    pullRequests,
    round,
  });

  it("閉じた PR だけで終わったときは、事実に合う 1 行を出す", () => {
    setup([ended("no_pull_request", [pr({ dropReason: "closed" })])]);
    expect(screen.getByText("PR が閉じられたため、自動レビューをしませんでした。")).toBeTruthy();
  });

  it("外した理由があれば、サーバーのコメントと同じ文で、PR ごとに理由を出す", () => {
    setup(
      [
        ended("no_pull_request", [
          pr({ dropReason: "too_large", lines: 12345 }),
          pr({ number: 13, url: "u13", dropReason: "ci_failed" }),
          pr({ number: 14, url: "u14", dropReason: "one_per_repository" }),
          pr({ number: 15, url: "u15", dropReason: "not_reviewed" }),
          pr({ number: 16, url: "u16", dropReason: "closed" }),
        ]),
      ],
      { maxLines: 1000 },
    );
    expect(screen.getByText("自動レビューをしませんでした。")).toBeTruthy();
    expect(screen.getByText("your-org/web#12: 変更が 12,345 行あり、自動レビューの上限(1,000 行)を超えるため、見ていません")).toBeTruthy();
    expect(screen.getByText("your-org/web#13: CI が失敗したため、見ていません")).toBeTruthy();
    expect(screen.getByText("your-org/web#14: 1 つのリポジトリで一度に見られる PR は 1 つのため、見ていません")).toBeTruthy();
    expect(screen.getByText("your-org/web#15: レビューが書かれなかったため、見ていません")).toBeTruthy();
    // 閉じた PR は伝えない
    expect(screen.queryByText(/#16/)).toBeNull();
  });

  it("伝える理由が無く、閉じた PR でもなければ、何も出さない。知らない理由を大きすぎるとは書かない", () => {
    const { container } = setup([ended("no_pull_request", [pr({ dropReason: "clean" })])]);
    expect(container.textContent).toBe("");
    cleanup();
    const second = setup([ended("no_pull_request", [pr({ dropReason: "future_reason" as never })])]);
    expect(second.container.textContent).not.toContain("上限");
  });

  it("2 回目の確認の前に終わったときは、確認をしなかったと出す", () => {
    setup([ended("no_pull_request", [pr({ dropReason: "ci_timeout" })], 2)]);
    expect(screen.getByText("修正の後の確認をしませんでした。")).toBeTruthy();
    expect(screen.getByText("your-org/web#12: CI が 30 分で終わらなかったため、見ていません")).toBeTruthy();
  });

  it("agent_gone はエージェントが消えたことを出す", () => {
    setup([ended("agent_gone", [])]);
    expect(
      screen.getByText("次に動かすエージェントが消えたか、このタスクを見られないか、設定から外れたため、レビューの流れを止めました。"),
    ).toBeTruthy();
  });

  it("run の終わり方から分かる理由(clean など)と、最新でない流れは出さない", () => {
    const { container } = setup([ended("clean", [])]);
    expect(container.textContent).toBe("");
    cleanup();
    // 新しい順。最新が clean なら、古い no_pull_request は出さない
    const second = setup([ended("clean", []), ended("no_pull_request", [pr({ dropReason: "closed" })])]);
    expect(second.container.textContent).toBe("");
  });
});
