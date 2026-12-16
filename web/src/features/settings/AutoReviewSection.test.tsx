import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { agentRoutes } from "../../testing/agentRoutes";
import { failingRoute, fakeApi, pendingRoute, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { sampleAgents, sampleWorkspace } from "../../testing/samples";
import { AutoReviewSection } from "./AutoReviewSection";

const ws = sampleWorkspace.id;
const putPath = "/api/workspaces/{workspaceId}/agent-review-settings";
const reviewer = sampleAgents[1];

// Radix の Select は開くときに jsdom に無い関数を呼ぶ
beforeAll(() => {
  Element.prototype.scrollIntoView ??= () => {};
  Element.prototype.hasPointerCapture ??= () => false;
  Element.prototype.releasePointerCapture ??= () => {};
});

function spyPut(routes: FakeRoutes) {
  const fn = vi.fn(routes.PUT?.[putPath] as FakeRoute);
  routes.PUT = { ...routes.PUT, [putPath]: fn };
  return fn;
}

function setup(routes: FakeRoutes, onNavigate?: (href: string) => void) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        <AutoReviewSection workspaceId={ws} onNavigate={onNavigate} />
      </AppContextProvider>
    </QueryClientProvider>,
  );
}

const body = (put: ReturnType<typeof vi.fn>) => (put.mock.calls[0][0] as { body: unknown }).body;

afterEach(cleanup);

describe("AutoReviewSection", () => {
  it("説明と、レビュー役(先頭は「なし」)・変更の行数の上限の欄を出す", async () => {
    const { routes } = agentRoutes();
    setup(routes);
    expect(await screen.findByRole("heading", { name: "自動レビュー" })).toBeTruthy();
    expect(
      screen.getByText(
        "エージェントが出した PR を、CI が通った後に別のエージェントがレビューし、直すべき指摘があれば PR を出したエージェントが直します。自動のレビューは、直した後の確認を含めて 2 回までです。非公開プロジェクトでは、レビュー役を参加者に足してください。",
      ),
    ).toBeTruthy();
    const select = screen.getByRole("combobox", { name: "レビュー役" });
    expect(select.textContent).toContain("なし");
    const lines = screen.getByRole("textbox", { name: "変更の行数の上限" }) as HTMLInputElement;
    expect(lines.value).toBe("1000");
    expect(screen.getByText("追加と削除の合計(1〜100,000)")).toBeTruthy();
  });

  it("レビュー役を選んで保存すると、レビュー役と上限を送る。「なし」に戻すとレビュー役を送らない", async () => {
    const { routes } = agentRoutes();
    const put = spyPut(routes);
    setup(routes);
    const u = userEvent.setup();
    await u.click(await screen.findByRole("combobox", { name: "レビュー役" }));
    await u.click(await screen.findByRole("option", { name: `${reviewer.displayName}(@${reviewer.name})` }));
    await u.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(body(put)).toEqual({ reviewerAgentId: reviewer.id, maxLines: 1000 });

    await u.click(await screen.findByRole("combobox", { name: "レビュー役" }));
    await u.click(await screen.findByRole("option", { name: "なし" }));
    await u.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(2));
    expect(put.mock.calls[1][0]).toEqual({ params: { path: { workspaceId: ws } }, body: { maxLines: 1000 } });
  });

  it("上限は 1〜100,000 の整数だけ保存できる", async () => {
    const { routes } = agentRoutes();
    const put = spyPut(routes);
    setup(routes);
    const u = userEvent.setup();
    const input = await screen.findByRole("textbox", { name: "変更の行数の上限" });
    const save = screen.getByRole("button", { name: "保存" }) as HTMLButtonElement;
    expect(save.disabled).toBe(true);
    for (const bad of ["0", "100001", "1.5", ""]) {
      await u.clear(input);
      if (bad !== "") await u.type(input, bad);
      expect(save.disabled).toBe(true);
      expect(screen.getByText("1〜100,000 の整数で入力してください")).toBeTruthy();
    }
    await u.clear(input);
    await u.type(input, "100000");
    expect(save.disabled).toBe(false);
    await u.click(save);
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(body(put)).toEqual({ maxLines: 100000 });
  });

  it("レビュー用の App が無ければ、レビュー役を新しく選べず、GitHub 連携へのリンクを出す。上限は保存できる", async () => {
    const { routes } = agentRoutes({ reviewerAppRegistered: false });
    const put = spyPut(routes);
    setup(routes);
    const u = userEvent.setup();
    const select = await screen.findByRole("combobox", {
      name: "レビュー役",
      description: /先に GitHub 連携でレビュー用の App を作ってください/,
    });
    const link = screen.getByRole("link", { name: "GitHub 連携" });
    expect(link.getAttribute("href")).toBe(`/w/${ws}/settings/github`);
    await u.click(select);
    const option = await screen.findByRole("option", { name: `${reviewer.displayName}(@${reviewer.name})` });
    expect(option.getAttribute("aria-disabled")).toBe("true");
    expect(screen.getByRole("option", { name: "なし" }).getAttribute("aria-disabled")).toBeNull();
    await u.keyboard("{Escape}");
    const input = screen.getByRole("textbox", { name: "変更の行数の上限" });
    await u.clear(input);
    await u.type(input, "500");
    await u.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(body(put)).toEqual({ maxLines: 500 });
  });

  it("App が無くても今のレビュー役のままなら、上限だけの変更にレビュー役を載せて送る", async () => {
    const { routes } = agentRoutes({ reviewerAppRegistered: false, reviewerAgentId: reviewer.id });
    const put = spyPut(routes);
    setup(routes);
    const u = userEvent.setup();
    const input = await screen.findByRole("textbox", { name: "変更の行数の上限" });
    expect(screen.getByRole("combobox", { name: "レビュー役" }).textContent).toContain(reviewer.displayName);
    await u.clear(input);
    await u.type(input, "200");
    await u.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(body(put)).toEqual({ reviewerAgentId: reviewer.id, maxLines: 200 });
  });

  it("管理者でなければ値だけを出し、欄と保存は出さない", async () => {
    const { routes } = agentRoutes({ canManage: false, reviewerAgentId: reviewer.id });
    setup(routes);
    expect(await screen.findByText(reviewer.displayName)).toBeTruthy();
    expect(screen.getByText("1,000 行")).toBeTruthy();
    expect(screen.queryByRole("combobox")).toBeNull();
    expect(screen.queryByRole("textbox")).toBeNull();
    expect(screen.queryByRole("button", { name: "保存" })).toBeNull();
  });

  it("設定を読めなければ、エラーと再試行を出し、再試行で取り直す", async () => {
    const { routes } = agentRoutes();
    const get = vi.fn(() => Promise.reject(new Error("network")));
    routes.GET = { ...routes.GET, "/api/workspaces/{workspaceId}/agent-review-settings": get };
    setup(routes);
    expect(await screen.findByText("自動レビューの設定を読み込めませんでした")).toBeTruthy();
    expect(screen.getByRole("heading", { name: "自動レビュー" })).toBeTruthy();
    await userEvent.setup().click(screen.getByRole("button", { name: "再試行" }));
    await waitFor(() => expect(get).toHaveBeenCalledTimes(2));
  });

  it.each([
    ["読み込み中", pendingRoute, "読み込み中"],
    ["失敗", failingRoute, "名前を読み込めません"],
  ])("エージェントの一覧が%sでも、決まったレビュー役を「なし」と出さず、管理者が保存しても変わらない", async (_n, route, label) => {
    const { routes } = agentRoutes({ reviewerAgentId: reviewer.id });
    routes.GET = { ...routes.GET, "/api/workspaces/{workspaceId}/agents": route };
    const put = spyPut(routes);
    setup(routes);
    const u = userEvent.setup();
    const select = await screen.findByRole("combobox", { name: "レビュー役" });
    expect(select.textContent).toContain(label);
    expect(select.textContent).not.toContain("なし");
    const input = screen.getByRole("textbox", { name: "変更の行数の上限" });
    await u.clear(input);
    await u.type(input, "300");
    await u.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(body(put)).toEqual({ reviewerAgentId: reviewer.id, maxLines: 300 });
  });

  it("メンバーには、一覧が読めないレビュー役を「なし」と出さない。一覧に無ければ「不明なエージェント」", async () => {
    const { routes } = agentRoutes({ canManage: false, reviewerAgentId: reviewer.id });
    routes.GET = { ...routes.GET, "/api/workspaces/{workspaceId}/agents": pendingRoute };
    setup(routes);
    expect(await screen.findByText("読み込み中")).toBeTruthy();
    expect(screen.queryByText("なし")).toBeNull();
    cleanup();
    const other = agentRoutes({ canManage: false, reviewerAgentId: "00000000-0000-4000-8000-0000000000ff" });
    setup(other.routes);
    expect(await screen.findByText("不明なエージェント")).toBeTruthy();
  });

  it("リンクは onNavigate で遷移する", async () => {
    const { routes } = agentRoutes({ reviewerAppRegistered: false });
    const onNavigate = vi.fn();
    setup(routes, onNavigate);
    await userEvent.setup().click(await screen.findByRole("link", { name: "GitHub 連携" }));
    expect(onNavigate).toHaveBeenCalledWith(`/w/${ws}/settings/github`);
  });
});
