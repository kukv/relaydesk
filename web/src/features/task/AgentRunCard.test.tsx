import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { clearNotice, useNotice } from "../../app/notice";
import { fakeApi, type FakeRoutes } from "../../testing/fakeApi";
import { sampleAgentRuns, sampleWorkspace } from "../../testing/samples";
import { AgentRunCard } from "./AgentRunCard";
import type { AgentRun } from "./useAgentRuns";

const ws = sampleWorkspace.id;
const [completed, running, failed, canceled] = sampleAgentRuns;
const cancelPath = "/api/workspaces/{workspaceId}/agent-runs/{runId}/cancel";

function Notice() {
  return <p data-testid="notice">{useNotice()?.message}</p>;
}

function setup(run: AgentRun, opts: { canEdit?: boolean; routes?: FakeRoutes; onShowQuestion?: () => void } = {}) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const invalidate = vi.spyOn(client, "invalidateQueries");
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(opts.routes ?? {})} auth={auth}>
        <AgentRunCard
          workspaceId={ws}
          taskId="t1"
          run={run}
          requesterName="佐藤 花子"
          canEdit={opts.canEdit ?? true}
          onShowQuestion={opts.onShowQuestion}
        />
        <Notice />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  return { invalidate };
}

afterEach(() => {
  cleanup();
  clearNotice();
});

describe("AgentRunCard", () => {
  it("エージェント名・依頼者・状態・使用量を出す", () => {
    setup(completed);
    expect(screen.getByText("実装担当")).toBeTruthy();
    expect(screen.getByText("佐藤 花子 の依頼")).toBeTruthy();
    expect(screen.getByText("完了")).toBeTruthy();
    expect(screen.getByText("12万 / 100万 トークン")).toBeTruthy();
  });

  it("CI 待ちは「CI 待ち」の札と中止のボタンが出る", () => {
    setup({ ...running, state: "waiting_ci" });
    expect(screen.getByText("CI 待ち")).toBeTruthy();
    expect(screen.getByRole("button", { name: "中止" })).toBeTruthy();
  });

  it("確認待ちは「確認待ち」の札と、質問を見る・中止のボタンが出る。質問を見るで onShowQuestion を呼ぶ", async () => {
    const onShowQuestion = vi.fn();
    setup({ ...running, state: "waiting_reply" }, { onShowQuestion });
    expect(screen.getByText("確認待ち")).toBeTruthy();
    expect(screen.getByRole("button", { name: "中止" })).toBeTruthy();
    await userEvent.setup().click(screen.getByRole("button", { name: "質問を見る" }));
    expect(onShowQuestion).toHaveBeenCalledTimes(1);
  });

  it("待っているものが提案なら「承認待ち」の札と、提案を見るのボタンが出る", async () => {
    const onShowQuestion = vi.fn();
    const proposal = { subtasks: [], createdTaskIds: [] };
    setup(
      { ...running, state: "waiting_reply", questions: [{ commentId: "c1", options: [], waiting: true, proposal }] },
      { onShowQuestion },
    );
    expect(screen.getByText("承認待ち")).toBeTruthy();
    expect(screen.queryByText("確認待ち")).toBeNull();
    expect(screen.queryByRole("button", { name: "質問を見る" })).toBeNull();
    await userEvent.setup().click(screen.getByRole("button", { name: "提案を見る" }));
    expect(onShowQuestion).toHaveBeenCalledTimes(1);
  });

  it("前の提案が使われず、今は質問を待っているなら「確認待ち」と質問を見るのまま", () => {
    const proposal = { subtasks: [], createdTaskIds: [] };
    setup(
      {
        ...running,
        state: "waiting_reply",
        questions: [
          { commentId: "c1", options: [], waiting: false, proposal },
          { commentId: "c2", options: [], waiting: true },
        ],
      },
      { onShowQuestion: vi.fn() },
    );
    expect(screen.getByText("確認待ち")).toBeTruthy();
    expect(screen.getByRole("button", { name: "質問を見る" })).toBeTruthy();
  });

  it("質問の吹き出しが今のタイムラインに無い(onShowQuestion が無い)ときは、質問を見るを出さない", () => {
    setup({ ...running, state: "waiting_reply" });
    expect(screen.getByText("確認待ち")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "質問を見る" })).toBeNull();
  });

  it("確認待ちでない run には質問を見るを出さない", () => {
    setup(running, { onShowQuestion: vi.fn() });
    expect(screen.queryByRole("button", { name: "質問を見る" })).toBeNull();
  });

  it("実行中は中止のボタンが出て、確認してから中止し、run の一覧を取り直す", async () => {
    const cancel = vi.fn(() => ({}));
    const { invalidate } = setup(running, { routes: { POST: { [cancelPath]: cancel } } });
    const u = userEvent.setup();
    await u.click(screen.getByRole("button", { name: "中止" }));
    expect(cancel).not.toHaveBeenCalled();
    const dialog = await screen.findByRole("dialog");
    await u.click(within(dialog).getByRole("button", { name: "中止する" }));
    await waitFor(() => expect(cancel).toHaveBeenCalledTimes(1));
    expect((cancel.mock.calls[0] as unknown as [{ params: { path: Record<string, string> } }])[0].params.path).toEqual({
      workspaceId: ws,
      runId: running.id,
    });
    await waitFor(() =>
      expect(invalidate.mock.calls.map((c) => (c[0] as { queryKey: unknown[] }).queryKey)).toContainEqual([
        "agentRuns",
        ws,
        "t1",
      ]),
    );
  });

  it("待機中にも出る。canEdit が false なら出さない", () => {
    setup({ ...running, state: "queued" });
    expect(screen.getByRole("button", { name: "中止" })).toBeTruthy();
    cleanup();
    setup(running, { canEdit: false });
    expect(screen.queryByRole("button", { name: "中止" })).toBeNull();
  });

  it("完了・失敗・中止には中止のボタンを出さない", () => {
    for (const run of [completed, failed, canceled]) {
      setup(run);
      expect(screen.queryByRole("button", { name: "中止" })).toBeNull();
      cleanup();
    }
  });

  it("中止に失敗したら通知で知らせる", async () => {
    const cancel = () => {
      throw new ApiError(500, "internal", "boom");
    };
    setup(running, { routes: { POST: { [cancelPath]: cancel } } });
    const u = userEvent.setup();
    await u.click(screen.getByRole("button", { name: "中止" }));
    await u.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "中止する" }));
    await waitFor(() => expect(screen.getByTestId("notice").textContent).toContain("中止できませんでした"));
  });

  it("終わった run の中止(409)は、すでに終わっていると通知する", async () => {
    const cancel = () => {
      throw new ApiError(409, "conflict", "already ended");
    };
    setup(running, { routes: { POST: { [cancelPath]: cancel } } });
    const u = userEvent.setup();
    await u.click(screen.getByRole("button", { name: "中止" }));
    await u.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "中止する" }));
    await waitFor(() => expect(screen.getByTestId("notice").textContent).toBe("この run はすでに終わっています。"));
  });

  it("失敗と中止のときだけ終わった理由の文を出す", () => {
    setup(failed);
    expect(screen.getByText("トークンの上限に達したため止まりました")).toBeTruthy();
    cleanup();
    setup(canceled);
    expect(screen.getByText("中止されました")).toBeTruthy();
    cleanup();
    setup(completed);
    expect(screen.queryByText(/止まりました|中止されました/)).toBeNull();
  });

  it("auth_failed の run には Anthropic への認証に失敗した旨を出す", () => {
    setup({ ...failed, endReason: "auth_failed" });
    expect(screen.getByText("Anthropic への認証に失敗しました")).toBeTruthy();
  });

  it("sandbox_lost の run には作業場所が消えた旨を出す", () => {
    setup({ ...failed, endReason: "sandbox_lost" });
    expect(screen.getByText("作業場所(サンドボックス)が 2 回消えたため止めました")).toBeTruthy();
  });

  it("internal_error の run には内部のエラーで止めた旨を出す", () => {
    setup({ ...failed, endReason: "internal_error" });
    expect(screen.getByText("relaydesk の内部のエラーで止めました")).toBeTruthy();
  });

  it("blocked の run には前提が終わっていないため着手しなかった旨を出す", () => {
    setup({ ...canceled, endReason: "blocked" });
    expect(screen.getByText("前提のタスクが終わっていないため、着手しませんでした")).toBeTruthy();
  });

  it("消えたエージェントは「削除されたエージェント」と出す", () => {
    setup({ ...completed, agent: undefined });
    expect(screen.getByText("削除されたエージェント")).toBeTruthy();
  });

  it("要約が 6 件以上なら新しい 5 件だけ出し、「すべて表示」で全部出す。失敗の要約は警告の色", async () => {
    const steps = Array.from({ length: 7 }, (_, i) => ({
      at: `2026-12-11T09:0${i}:00Z`,
      tool: "tool",
      summary: `要約${i + 1}`,
      isError: i === 6,
    }));
    setup({ ...completed, steps });
    const list = screen.getByRole("list", { name: "ツールの実行" });
    expect(within(list).getAllByRole("listitem")).toHaveLength(5);
    expect(screen.queryByText("要約2")).toBeNull();
    expect(screen.getByText("要約7").closest("li")?.className).toContain("text-warning-ink");
    await userEvent.setup().click(screen.getByRole("button", { name: "すべて表示" }));
    expect(within(list).getAllByRole("listitem")).toHaveLength(7);
    expect(screen.getByText("要約1")).toBeTruthy();
  });

  it("自動レビューの run には「自動レビュー」の印を出し、レビューの指摘の件数を 0 件でも出す", () => {
    setup({ ...completed, mode: "review", origin: "auto_review", review: { mustFix: 3, optional: 1 } });
    expect(screen.getByText("自動レビュー")).toBeTruthy();
    expect(screen.getByText("直すべき 3 件・任意 1 件")).toBeTruthy();
    cleanup();
    setup({ ...completed, mode: "review", origin: "mention", review: { mustFix: 0, optional: 0 } });
    expect(screen.queryByText("自動レビュー")).toBeNull();
    expect(screen.getByText("直すべき 0 件・任意 0 件")).toBeTruthy();
  });

  it("レビューの指摘を直す run には「レビューの指摘」の印を出し、件数は出さない", () => {
    setup({ ...completed, origin: "review_findings" });
    expect(screen.getByText("レビューの指摘")).toBeTruthy();
    expect(screen.queryByText(/直すべき/)).toBeNull();
  });

  it("自動化の run には「自動修正」の印を出す", () => {
    setup({ ...completed, origin: "automation" });
    expect(screen.getByText("自動修正")).toBeTruthy();
  });

  it("人のメンションの run には、出どころの印も件数も出さない", () => {
    setup(completed);
    expect(screen.queryByText("自動レビュー")).toBeNull();
    expect(screen.queryByText("レビューの指摘")).toBeNull();
    expect(screen.queryByText(/直すべき/)).toBeNull();
  });

  it("review_unavailable で止まった理由を出す", () => {
    setup({ ...canceled, mode: "review", origin: "auto_review", endReason: "review_unavailable" });
    expect(screen.getByText("レビューできる PR か、レビュー用の App が無いため、止めました")).toBeTruthy();
  });
});
