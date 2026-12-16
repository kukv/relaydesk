import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import type { components } from "../../api/schema.gen";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { clearNotice, useNotice } from "../../app/notice";
import { fakeApi } from "../../testing/fakeApi";
import { sampleComments, sampleTasks, sampleWorkspace } from "../../testing/samples";
import { QuestionOptions } from "./QuestionOptions";

type Question = components["schemas"]["AgentRunQuestion"];

const ws = sampleWorkspace.id;
const task = sampleTasks[1];
const commentsPath = "/api/workspaces/{workspaceId}/tasks/{taskId}/comments";
const note = "返信で答えることもできます";
const question: Question = { commentId: "q1", options: ["はい", "いいえ"], waiting: true };

function Notice() {
  return <p data-testid="notice">{useNotice()?.message}</p>;
}

type Init = { params: { path: Record<string, string> }; body: { body: string; parentId?: string } };

function setup(q: Question = question, opts: { canComment?: boolean; post?: (init: Init) => unknown } = {}) {
  const post = vi.fn(opts.post ?? (() => ({ data: sampleComments[0] })));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi({ POST: { [commentsPath]: post as (init: unknown) => unknown } })} auth={auth}>
        <QuestionOptions workspaceId={ws} taskId={task.id} question={q} canComment={opts.canComment ?? true} />
        <Notice />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  return { post };
}

const button = (name: string) => screen.getByRole("button", { name }) as HTMLButtonElement;

afterEach(() => {
  cleanup();
  clearNotice();
});

describe("QuestionOptions", () => {
  it("押すと、選択肢の文がそのまま本文の、質問への返信が 1 件送られる", async () => {
    const { post } = setup({ commentId: "q1", options: ["  そのまま 使う ", "いいえ"], waiting: true });
    await userEvent.setup().click(button("そのまま 使う"));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    const init = post.mock.calls[0][0];
    expect(init.params.path).toEqual({ workspaceId: ws, taskId: task.id });
    expect(init.body).toEqual({ body: "  そのまま 使う ", parentId: "q1" });
  });

  it("待っている間は返信で答えられる旨も出る", () => {
    setup();
    expect(screen.getByText(note)).toBeTruthy();
    expect(button("はい").disabled).toBe(false);
  });

  it("同じ tick で 2 回押しても 1 件しか送らない", async () => {
    const { post } = setup();
    const yes = button("はい");
    act(() => {
      yes.click();
      yes.click();
    });
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
  });

  it("送ったあとは、一覧を取り直す前でも押せないまま", async () => {
    const { post } = setup();
    await userEvent.setup().click(button("はい"));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect(button("はい").disabled).toBe(true);
    expect(button("いいえ").disabled).toBe(true);
  });

  it("失敗したらまた押せて、通知が出る", async () => {
    const { post } = setup(question, {
      post: () => {
        throw new ApiError(500, "internal", "boom");
      },
    });
    const u = userEvent.setup();
    await u.click(button("はい"));
    await waitFor(() => expect(screen.getByTestId("notice").textContent).toContain("送信できませんでした"));
    expect(button("はい").disabled).toBe(false);
    expect(button("いいえ").disabled).toBe(false);
    await u.click(button("いいえ"));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(2));
  });

  it("コメントできないときは押せず、返信の案内も出さない", async () => {
    const { post } = setup(question, { canComment: false });
    expect(button("はい").disabled).toBe(true);
    expect(screen.queryByText(note)).toBeNull();
    await userEvent.setup().click(button("はい"));
    expect(post).not.toHaveBeenCalled();
  });

  it("答えたあと(waiting が false)は、選択肢は残るが押せず、案内も出ない", async () => {
    const { post } = setup({ ...question, waiting: false });
    expect(button("はい").disabled).toBe(true);
    expect(button("いいえ").disabled).toBe(true);
    expect(screen.queryByText(note)).toBeNull();
    await userEvent.setup().click(button("はい"));
    expect(post).not.toHaveBeenCalled();
  });

  it("選択肢が無く待っているときは、案内の文だけ", () => {
    setup({ commentId: "q1", options: [], waiting: true });
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.getByText(note)).toBeTruthy();
  });

  it("選択肢が無く待っていなければ、何も出さない", () => {
    setup({ commentId: "q1", options: [], waiting: false });
    expect(screen.queryByText(note)).toBeNull();
    expect(screen.queryByRole("button")).toBeNull();
  });
});
