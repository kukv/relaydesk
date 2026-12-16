import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { clearNotice, useNotice } from "../../app/notice";
import { fakeApi } from "../../testing/fakeApi";
import { sampleAgentRuns, sampleMembers, sampleTasks, sampleWorkspace } from "../../testing/samples";
import { SplitProposal, type ProposalQuestion } from "./SplitProposal";
import { useAgentRuns, type AgentRun } from "./useAgentRuns";
import { useComments } from "./useTask";

const ws = sampleWorkspace.id;
const task = sampleTasks[1];
const [hanako] = sampleMembers;
const approvePath = "/api/workspaces/{workspaceId}/agent-runs/{runId}/approve-proposal";
const approveName = "この分け方で作る";
const note = "直したい点は返信で伝えられます";
const unused = "この提案は使われませんでした";

const waiting: ProposalQuestion = {
  commentId: "q1",
  options: [],
  waiting: true,
  proposal: {
    subtasks: [
      { title: "API を *足す*", body: "**一覧**を返す", after: [] },
      { title: "画面に出す", body: "一覧を描く", after: [1] },
      { title: "説明を書く", body: "使い方を書く", after: [1, 2] },
    ],
    createdTaskIds: [],
  },
};
const unusedQuestion: ProposalQuestion = { ...waiting, waiting: false };
const approved: ProposalQuestion = {
  ...waiting,
  waiting: false,
  proposal: {
    ...waiting.proposal,
    approvedBy: hanako.principal.id,
    createdTaskIds: [sampleTasks[3].id, sampleTasks[2].id],
  },
};

type Init = { params: { path: Record<string, string> }; body: unknown };

// run の一覧とコメントも取り、承認の後の取り直しの効き目まで確かめる
function Harness({ canEdit, onNavigate }: { canEdit: boolean; onNavigate: (href: string) => void }) {
  const run = useAgentRuns(ws, task.id).data?.[0];
  useComments(ws, task.id);
  const notice = useNotice();
  if (run === undefined) return null;
  return (
    <>
      <SplitProposal
        workspaceId={ws}
        taskId={task.id}
        runId={run.id}
        question={run.questions[0] as ProposalQuestion}
        members={sampleMembers}
        canEdit={canEdit}
        onNavigate={onNavigate}
      />
      <p data-testid="notice">{notice?.message}</p>
    </>
  );
}

async function setup(
  question: ProposalQuestion = waiting,
  opts: { canEdit?: boolean; approve?: () => unknown; goneTaskIds?: string[] } = {},
) {
  const state = { question };
  const approve = vi.fn(opts.approve ?? (() => ({})));
  const runs = vi.fn((): { data: AgentRun[] } | Promise<{ data: AgentRun[] }> => ({
    data: [{ ...sampleAgentRuns[1], questions: [state.question] }],
  }));
  const comments = vi.fn(() => ({ data: [] }));
  const onNavigate = vi.fn();
  const api = fakeApi({
    GET: {
      "/api/workspaces/{workspaceId}/members": () => ({ data: sampleMembers }),
      "/api/workspaces/{workspaceId}/teams": () => ({ data: [] }),
      "/api/workspaces/{workspaceId}/tasks/{taskId}/agent-runs": runs,
      "/api/workspaces/{workspaceId}/tasks/{taskId}/comments": comments,
      "/api/workspaces/{workspaceId}/tasks/{taskId}": (init) => {
        const id = (init as Init).params.path.taskId;
        const found = sampleTasks.find((t) => t.id === id);
        if (found === undefined || opts.goneTaskIds?.includes(id)) throw new ApiError(404, "not_found", "gone");
        return { data: found };
      },
    },
    POST: { [approvePath]: approve as (init: unknown) => unknown },
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={api} auth={auth}>
        <Harness canEdit={opts.canEdit ?? true} onNavigate={onNavigate} />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  await screen.findByRole("button", { name: "子タスクの本文を見る" });
  return { state, approve, runs, comments, onNavigate };
}

const approveButton = () => screen.getByRole("button", { name: approveName }) as HTMLButtonElement;
const noticeText = () => screen.getByTestId("notice").textContent;
const failWith = (status: number) => () => {
  throw new ApiError(status, "error", "boom");
};

afterEach(() => {
  cleanup();
  clearNotice();
});

describe("SplitProposal の待っている提案", () => {
  it("承認のボタンと返信の案内が出て、押すと run とコメントの ID を送る", async () => {
    const { approve } = await setup();
    expect(screen.getByText(note)).toBeTruthy();
    expect(screen.queryByText(unused)).toBeNull();
    await userEvent.setup().click(approveButton());
    await waitFor(() => expect(approve).toHaveBeenCalledTimes(1));
    const init = (approve.mock.calls as unknown as [Init][])[0][0];
    expect(init.params.path).toEqual({ workspaceId: ws, runId: sampleAgentRuns[1].id });
    expect(init.body).toEqual({ commentId: "q1" });
  });

  it("同じ tick で 2 回押しても 1 回しか送らない", async () => {
    const { approve } = await setup();
    const button = approveButton();
    act(() => {
      button.click();
      button.click();
    });
    await waitFor(() => expect(approve).toHaveBeenCalled());
    await act(() => Promise.resolve());
    expect(approve).toHaveBeenCalledTimes(1);
  });

  it("成功しても取り直しが届くまでは押せず、届いたら承認の後の表示になる", async () => {
    const { state, runs } = await setup();
    let arrive = () => {};
    runs.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          arrive = () => resolve({ data: [{ ...sampleAgentRuns[1], questions: [approved] }] });
        }),
    );
    state.question = approved;
    await userEvent.setup().click(approveButton());
    await waitFor(() => expect(runs).toHaveBeenCalledTimes(2));
    expect(approveButton().disabled).toBe(true);
    act(() => arrive());
    expect(await screen.findByText("佐藤 花子が承認しました")).toBeTruthy();
    expect(screen.queryByRole("button", { name: approveName })).toBeNull();
  });

  it("失敗したら通知が出て、また押せる", async () => {
    const { approve } = await setup(waiting, { approve: failWith(500) });
    const u = userEvent.setup();
    await u.click(approveButton());
    await waitFor(() =>
      expect(noticeText()).toBe("提案を承認できませんでした。時間をおいてもう一度試してください"),
    );
    await waitFor(() => expect(approveButton().disabled).toBe(false));
    await u.click(approveButton());
    await waitFor(() => expect(approve).toHaveBeenCalledTimes(2));
  });

  it.each([
    [403, "この提案を承認する権限がありません"],
    [404, "この提案は見られなくなりました"],
  ])("%d は「%s」と知らせる", async (status, message) => {
    await setup(waiting, { approve: failWith(status) });
    await userEvent.setup().click(approveButton());
    await waitFor(() => expect(noticeText()).toBe(message));
  });

  it("409 は理由を知らせ、run とコメントを取り直す。まだ待っていればまた押せる", async () => {
    const { runs, comments } = await setup(waiting, { approve: failWith(409) });
    await userEvent.setup().click(approveButton());
    await waitFor(() =>
      expect(noticeText()).toBe(
        "この提案は承認できませんでした。返信で提案が作り直されたか、タスクやエージェントの状態が変わっています",
      ),
    );
    await waitFor(() => expect(runs).toHaveBeenCalledTimes(2));
    expect(comments).toHaveBeenCalledTimes(2);
    await waitFor(() => expect(approveButton().disabled).toBe(false));
  });

  it("409 の取り直しでもう待っていなければ、ボタンが消える", async () => {
    const { state } = await setup(waiting, { approve: failWith(409) });
    state.question = unusedQuestion;
    await userEvent.setup().click(approveButton());
    expect(await screen.findByText(unused)).toBeTruthy();
    expect(screen.queryByRole("button", { name: approveName })).toBeNull();
  });

  it("編集できない人は押せず、返信の案内も出ない", async () => {
    const { approve } = await setup(waiting, { canEdit: false });
    expect(approveButton().disabled).toBe(true);
    expect(screen.queryByText(note)).toBeNull();
    await userEvent.setup().click(approveButton());
    expect(approve).not.toHaveBeenCalled();
  });
});

describe("SplitProposal の子タスクの一覧と本文", () => {
  it.each([
    ["待っている", waiting, true],
    ["編集できない", waiting, false],
    ["承認の後", approved, true],
    ["使われなかった", unusedQuestion, true],
  ])("%s: 開かなくても、番号・文字のままのタイトル・順序がそろって出る", async (_, question, canEdit) => {
    await setup(question, { canEdit });
    const list = screen.getByRole("list", { name: "提案の子タスク" });
    expect(within(list).getAllByRole("listitem").map((li) => li.textContent)).toEqual([
      "1. API を *足す*",
      "2. 画面に出す(1 の後)",
      "3. 説明を書く(1、2 の後)",
    ]);
    expect(screen.queryByText("一覧を描く")).toBeNull();
  });

  it("待っているときは、一覧が承認のボタンより上に出る", async () => {
    await setup();
    const list = screen.getByRole("list", { name: "提案の子タスク" });
    expect(list.compareDocumentPosition(approveButton()) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("開くと、子タスクごとに番号とタイトルを付けて Markdown の本文が出る", async () => {
    await setup();
    expect(screen.queryByRole("list", { name: "子タスクの本文" })).toBeNull();
    await userEvent.setup().click(screen.getByRole("button", { name: "子タスクの本文を見る" }));
    const items = within(screen.getByRole("list", { name: "子タスクの本文" })).getAllByRole("listitem");
    expect(items).toHaveLength(3);
    expect(within(items[0]).getByText("1. API を *足す*")).toBeTruthy();
    expect(within(items[0]).getByText("一覧").tagName).toBe("STRONG");
    expect(within(items[1]).getByText("2. 画面に出す")).toBeTruthy();
    expect(within(items[1]).getByText("一覧を描く")).toBeTruthy();
    expect(within(items[2]).getByText("3. 説明を書く")).toBeTruthy();
    expect(within(items[2]).getByText("使い方を書く")).toBeTruthy();
  });
});

describe("SplitProposal の待っていない提案", () => {
  it("承認の後は、承認した人と、できた子タスクへのリンクが作った順に出る", async () => {
    const { onNavigate } = await setup(approved);
    expect(screen.getByText("佐藤 花子が承認しました")).toBeTruthy();
    expect(screen.queryByRole("button", { name: approveName })).toBeNull();
    expect(screen.queryByText(note)).toBeNull();
    expect(screen.queryByText(unused)).toBeNull();
    await waitFor(() => expect(screen.getAllByRole("link")).toHaveLength(2));
    const links = screen.getAllByRole("link");
    expect(links.map((a) => a.textContent)).toEqual(["WEB-4 受信箱の画面を作る", "WEB-3 一覧の絞り込みを足す"]);
    await userEvent.setup().click(links[0]);
    expect(onNavigate).toHaveBeenCalledWith(`/w/${ws}/tasks/WEB-4`);
  });

  it("できた子タスクの 1 つが 404 なら、そのリンクだけが出ない", async () => {
    await setup(approved, { goneTaskIds: [sampleTasks[3].id] });
    expect((await screen.findByRole("link")).textContent).toBe("WEB-3 一覧の絞り込みを足す");
  });

  it("承認した人がワークスペースに居なければ「不明なメンバー」と出す", async () => {
    await setup({ ...approved, proposal: { ...approved.proposal, approvedBy: "left" } });
    expect(screen.getByText("不明なメンバーが承認しました")).toBeTruthy();
  });

  it("承認されないまま待っていなければ、使われなかったと出て、本文は開ける", async () => {
    await setup(unusedQuestion);
    expect(screen.getByText(unused)).toBeTruthy();
    expect(screen.queryByRole("button", { name: approveName })).toBeNull();
    expect(screen.queryByText(note)).toBeNull();
    await userEvent.setup().click(screen.getByRole("button", { name: "子タスクの本文を見る" }));
    expect(screen.getByText("一覧を描く")).toBeTruthy();
  });
});
