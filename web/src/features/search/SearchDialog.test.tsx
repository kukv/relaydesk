import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { fakeApi, type FakeRoute } from "../../testing/fakeApi";
import { sampleWorkspace } from "../../testing/samples";
import { searchRoutes, sampleSearchResult } from "../../testing/searchRoutes";
import { SearchDialog } from "./SearchDialog";

const ws = sampleWorkspace.id;
type SearchInit = { params: { query: { q: string } } };

function setup(opts: { search?: FakeRoute; result?: typeof sampleSearchResult } = {}) {
  const search = vi.fn(opts.search ?? (() => ({ data: opts.result ?? sampleSearchResult })));
  const routes = searchRoutes({ search });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  const onNavigate = vi.fn();
  const onOpenChange = vi.fn();
  function Harness() {
    const [open, setOpen] = useState(true);
    return (
      <SearchDialog
        workspaceId={ws}
        open={open}
        onOpenChange={(next) => {
          onOpenChange(next);
          setOpen(next);
        }}
        onNavigate={onNavigate}
      />
    );
  }
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        <Harness />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  return { search, onNavigate, onOpenChange, user: userEvent.setup() };
}

const box = () => screen.getByRole("searchbox", { name: "タスクとコメントを検索" });
// デバウンス(250ms)を過ぎても送っていないことを確かめるために待つ
const waitPastDebounce = () => act(() => new Promise((r) => setTimeout(r, 400)));
const lastQuery = (search: ReturnType<typeof vi.fn>) => (search.mock.calls.at(-1)?.[0] as SearchInit).params.query.q;

afterEach(cleanup);

describe("SearchDialog", () => {
  it("開くと検索欄にフォーカスがある", async () => {
    setup();
    expect(screen.getByRole("dialog", { name: "検索" })).toBeTruthy();
    expect(document.activeElement).toBe(box());
  });

  it("結果はタスクとコメントに分かれ、一致部分を強調する", async () => {
    const { search, user } = setup();
    await user.type(box(), "添付");
    const tasks = await screen.findByRole("group", { name: "タスク 3 件" });
    const comments = screen.getByRole("group", { name: "コメント 1 件" });
    expect(lastQuery(search)).toBe("添付");
    expect(within(tasks).getAllByRole("link").map((a) => a.getAttribute("href"))).toEqual([
      `/w/${ws}/tasks/WEB-7`,
      `/w/${ws}/tasks/WEB-8`,
      `/w/${ws}/tasks/OPS-3`,
    ]);
    // タスクの行はキー・タイトル・プロジェクト名
    const first = within(tasks).getAllByRole("link")[0];
    expect(within(first).getByText("WEB-7")).toBeTruthy();
    expect(within(first).getByText("Web 画面の刷新")).toBeTruthy();
    expect(within(tasks).getAllByRole("link")[2].textContent).toContain("サーバー基盤");
    // 一致部分は mark
    expect([...tasks.querySelectorAll("mark")].map((m) => m.textContent)).toEqual(["添付", "添付"]);
    // コメントの行は抜粋とタスク。開くのはそのタスク
    const comment = within(comments).getByRole("link");
    expect(comment.getAttribute("href")).toBe(`/w/${ws}/tasks/WEB-7`);
    expect(comment.querySelector("mark")?.textContent).toBe("添付");
    expect(comment.textContent).toContain("WEB-7 添付ファイルのプレビュー");
  });

  it("IME の変換中は検索せず、確定した文字で探す。変換確定の Enter では移らない", async () => {
    const { search, onNavigate, user } = setup();
    fireEvent.compositionStart(box());
    fireEvent.change(box(), { target: { value: "てんぷ" } });
    await waitPastDebounce();
    expect(search).not.toHaveBeenCalled();
    expect((box() as HTMLInputElement).value).toBe("てんぷ");

    fireEvent.change(box(), { target: { value: "添付" } });
    fireEvent.keyDown(box(), { key: "Enter", isComposing: true });
    fireEvent.compositionEnd(box());
    await screen.findByRole("group", { name: "タスク 3 件" });
    expect(search).toHaveBeenCalledTimes(1);
    expect(lastQuery(search)).toBe("添付");

    // 結果が出た後でも、変換確定の Enter(isComposing / Safari の keyCode 229)では開かない
    fireEvent.compositionStart(box());
    fireEvent.keyDown(box(), { key: "Enter", isComposing: true });
    fireEvent.keyDown(box(), { key: "Enter", keyCode: 229 });
    fireEvent.compositionEnd(box());
    expect(onNavigate).not.toHaveBeenCalled();
    expect(screen.getByRole("dialog", { name: "検索" })).toBeTruthy();
    // 変換確定ではない Enter なら開く
    await user.keyboard("{Enter}");
    expect(onNavigate).toHaveBeenCalledWith(`/w/${ws}/tasks/WEB-7`);
  });

  it("↑↓ で選び、Enter でタスクの詳細へ移って閉じる。コメントはそのタスクへ", async () => {
    const { onNavigate, onOpenChange, user } = setup();
    await user.type(box(), "添付");
    await screen.findByRole("group", { name: "タスク 3 件" });
    const current = () => screen.getAllByRole("link").find((a) => a.getAttribute("aria-current") === "true");
    expect(current()?.textContent).toContain("WEB-7");
    await user.keyboard("{ArrowUp}");
    expect(current()?.textContent).toContain("WEB-7");
    await user.keyboard("{ArrowDown}");
    expect(current()?.textContent).toContain("WEB-8");
    await user.keyboard("{ArrowDown}{ArrowDown}{ArrowDown}");
    // 最後(コメント)で止まる
    expect(current()?.textContent).toContain("画像と PDF");
    await user.keyboard("{Enter}");
    expect(onNavigate).toHaveBeenCalledWith(`/w/${ws}/tasks/WEB-7`);
    expect(onOpenChange).toHaveBeenCalledWith(false);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("↓ で選んだタスクを Enter で開く", async () => {
    const { onNavigate, user } = setup();
    await user.type(box(), "添付");
    await screen.findByRole("group", { name: "タスク 3 件" });
    await user.keyboard("{ArrowDown}{Enter}");
    expect(onNavigate).toHaveBeenCalledWith(`/w/${ws}/tasks/WEB-8`);
  });

  it("行を押すとそのタスクへ移る", async () => {
    const { onNavigate, onOpenChange, user } = setup();
    await user.type(box(), "添付");
    const tasks = await screen.findByRole("group", { name: "タスク 3 件" });
    await user.click(within(tasks).getAllByRole("link")[2]);
    expect(onNavigate).toHaveBeenCalledWith(`/w/${ws}/tasks/OPS-3`);
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("Esc で閉じる", async () => {
    const { onOpenChange, user } = setup();
    await user.type(box(), "添付");
    await user.keyboard("{Escape}");
    expect(onOpenChange).toHaveBeenCalledWith(false);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("101 文字は検索せず「100 文字までで入力してください」。100 文字なら探す", async () => {
    const { search } = setup();
    fireEvent.change(box(), { target: { value: "あ".repeat(101) } });
    expect(await screen.findByText("100 文字までで入力してください")).toBeTruthy();
    await waitPastDebounce();
    expect(search).not.toHaveBeenCalled();

    // 前後の空白は数えない
    fireEvent.change(box(), { target: { value: ` ${"あ".repeat(100)} ` } });
    await waitFor(() => expect(search).toHaveBeenCalledTimes(1));
    expect(lastQuery(search)).toBe("あ".repeat(100));
    expect(screen.queryByText("100 文字までで入力してください")).toBeNull();
  });

  it("空白だけなら検索しない", async () => {
    const { search, user } = setup();
    await user.type(box(), "   ");
    await waitPastDebounce();
    expect(search).not.toHaveBeenCalled();
  });

  it("0 件なら「一致するタスクとコメントはありません」", async () => {
    const { user } = setup({ result: { tasks: [], comments: [] } });
    await user.type(box(), "存在しない");
    expect(await screen.findByText("一致するタスクとコメントはありません")).toBeTruthy();
    expect(screen.queryByRole("group")).toBeNull();
  });

  it("取得に失敗したら、することが分かる文を出す", async () => {
    const { user } = setup({ search: () => Promise.reject(new Error("network")) });
    await user.type(box(), "添付");
    expect(await screen.findByText("検索できませんでした。時間をおいてもう一度試してください")).toBeTruthy();
  });

  it("「すべての結果」の画面へのリンクは無い(デザイン §8.4)", async () => {
    const { user } = setup();
    await user.type(box(), "添付");
    await screen.findByRole("group", { name: "タスク 3 件" });
    const dialog = screen.getByRole("dialog", { name: "検索" });
    expect(within(dialog).queryByText(/すべての結果/)).toBeNull();
    // リンクは結果の行だけ
    expect(within(dialog).getAllByRole("link")).toHaveLength(4);
  });
});
