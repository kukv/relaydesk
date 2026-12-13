import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { agentRoutes } from "../../testing/agentRoutes";
import { fakeApi, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { sampleAgents, sampleWorkspace } from "../../testing/samples";
import { AgentsPage } from "./AgentsPage";

const ws = sampleWorkspace.id;
const listPath = "/api/workspaces/{workspaceId}/agents";
const itemPath = "/api/workspaces/{workspaceId}/agents/{agentId}";

function spy(routes: FakeRoutes, method: keyof FakeRoutes, path: string) {
  const fn = vi.fn(routes[method]?.[path] as FakeRoute);
  routes[method] = { ...routes[method], [path]: fn };
  return fn;
}

function setup(routes: FakeRoutes) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const invalidate = vi.spyOn(client, "invalidateQueries");
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        <AgentsPage workspaceId={ws} embedded />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  return { client, invalidate };
}

afterEach(() => {
  cleanup();
});

describe("AgentsPage の run の上限と予算", () => {
  const putPath = "/api/workspaces/{workspaceId}/agent-settings";
  const field = (name: string) => screen.getByRole("textbox", { name }) as HTMLInputElement;

  it("管理者は上限を保存できる。範囲外(99,999)では保存を押せない。本文には 3 つの値をすべて入れる", async () => {
    const { routes } = agentRoutes();
    const put = spy(routes, "PUT", putPath);
    setup(routes);
    const u = userEvent.setup();
    const input = (await screen.findByRole("textbox", { name: "run ごとのトークンの上限" })) as HTMLInputElement;
    expect(input.value).toBe("1000000");
    const save = screen.getByRole("button", { name: "保存" }) as HTMLButtonElement;
    expect(save.disabled).toBe(true);
    await u.clear(input);
    await u.type(input, "99999");
    expect(save.disabled).toBe(true);
    await u.clear(input);
    await u.type(input, "100000001");
    expect(save.disabled).toBe(true);
    await u.clear(input);
    await u.type(input, "2000000");
    expect(save.disabled).toBe(false);
    await u.click(save);
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect((put.mock.calls[0][0] as { body: unknown }).body).toEqual({
      runTokenLimit: 2000000,
      maxConcurrentRuns: 2,
      monthlyTokenBudget: 20000000,
    });
    await waitFor(() => expect(field("run ごとのトークンの上限").value).toBe("2000000"));
  });

  it("管理者は同時に動かす run の数(1〜4)と月の予算(1,000,000〜10,000,000,000)を変えられる", async () => {
    const { routes } = agentRoutes();
    const put = spy(routes, "PUT", putPath);
    setup(routes);
    const u = userEvent.setup();
    const concurrent = (await screen.findByRole("textbox", { name: "同時に動かす run の数" })) as HTMLInputElement;
    const budget = field("月のトークンの予算");
    expect(concurrent.value).toBe("2");
    expect(budget.value).toBe("20000000");
    const save = screen.getByRole("button", { name: "保存" }) as HTMLButtonElement;
    for (const bad of ["0", "5"]) {
      await u.clear(concurrent);
      await u.type(concurrent, bad);
      expect(save.disabled).toBe(true);
    }
    await u.clear(concurrent);
    await u.type(concurrent, "4");
    for (const bad of ["999999", "10000000001"]) {
      await u.clear(budget);
      await u.type(budget, bad);
      expect(save.disabled).toBe(true);
    }
    await u.clear(budget);
    await u.type(budget, "5000000");
    expect(save.disabled).toBe(false);
    await u.click(save);
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect((put.mock.calls[0][0] as { body: unknown }).body).toEqual({
      runTokenLimit: 1000000,
      maxConcurrentRuns: 4,
      monthlyTokenBudget: 5000000,
    });
  });

  it("今月の使用量を予算と並べて出す", async () => {
    setup(agentRoutes().routes);
    expect(await screen.findByText("今月の使用量: 1,234,567 / 20,000,000 トークン(UTC の暦月)")).toBeTruthy();
  });

  it("管理者でなければ入力が無く、値を読むだけ", async () => {
    setup(agentRoutes({ canManage: false }).routes);
    expect(await screen.findByText("1,000,000 トークン")).toBeTruthy();
    expect(screen.getByText("2 件")).toBeTruthy();
    expect(screen.getByText("20,000,000 トークン")).toBeTruthy();
    expect(screen.getByText("今月の使用量: 1,234,567 / 20,000,000 トークン(UTC の暦月)")).toBeTruthy();
    expect(screen.queryByRole("textbox")).toBeNull();
  });
});

describe("AgentsPage", () => {
  it("一覧に表示名・@名前・モデルを出す", async () => {
    setup(agentRoutes().routes);
    const list = await screen.findByRole("list", { name: "エージェントの一覧" });
    const rows = within(list).getAllByRole("listitem");
    expect(rows[0].textContent).toContain("実装担当");
    expect(rows[0].textContent).toContain("@coder");
    expect(rows[0].textContent).toContain("claude-opus-5-5 · high");
  });

  it("編集で effort を選んで保存すると、effort を送る", async () => {
    const { routes } = agentRoutes();
    const patch = spy(routes, "PATCH", itemPath);
    setup(routes);
    const u = userEvent.setup();
    await u.click(await screen.findByRole("button", { name: "実装担当を編集" }));
    const dialog = await screen.findByRole("dialog");
    const trigger = within(dialog).getByRole("combobox", { name: "effort" });
    expect(trigger.textContent).toContain("high");
    // Radix の Select は jsdom に無い API を使うので、テストの間だけ補う
    const proto = window.HTMLElement.prototype as unknown as Record<string, unknown>;
    const shims = { hasPointerCapture: () => false, releasePointerCapture: () => {}, scrollIntoView: () => {} };
    const saved = Object.keys(shims).map((k) => [k, Object.getOwnPropertyDescriptor(proto, k)] as const);
    Object.assign(proto, shims);
    try {
      fireEvent.pointerDown(trigger, { button: 0, ctrlKey: false, pointerType: "mouse" });
      const option = await screen.findByRole("option", { name: "max" });
      fireEvent.pointerUp(option, { button: 0, pointerType: "mouse" });
      fireEvent.click(option);
    } finally {
      for (const [k, d] of saved) {
        if (d) Object.defineProperty(proto, k, d);
        else delete proto[k];
      }
    }
    // 選択肢を閉じた後も jsdom では dialog が aria-hidden のまま残るので、hidden を許す
    fireEvent.click(within(dialog).getByRole("button", { name: "保存", hidden: true }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect((patch.mock.calls[0][0] as { body: { effort: string } }).body.effort).toBe("max");
  });

  it("管理者でなければ、作るボタンも編集・削除も出さない", async () => {
    setup(agentRoutes({ canManage: false }).routes);
    expect(await screen.findByText("@coder")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "エージェントを作る" })).toBeNull();
    expect(screen.queryByRole("button", { name: /編集/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /削除/ })).toBeNull();
  });

  it("無効なら案内を出し、作るボタンは出さない", async () => {
    setup(agentRoutes({ enabled: false }).routes);
    expect(
      await screen.findByText("Anthropic の Workload Identity Federation(ANTHROPIC_FEDERATION_RULE_ID と ANTHROPIC_ORGANIZATION_ID)が設定されていないため、エージェントを使えません"),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "エージェントを作る" })).toBeNull();
  });

  it("作成のフォームにキーの欄が無く、本文に apiKey が入らない。成功後に一覧と関連のキャッシュを取り直す", async () => {
    const { routes } = agentRoutes({ agents: [] });
    const create = spy(routes, "POST", listPath);
    const list = spy(routes, "GET", listPath);
    const { invalidate } = setup(routes);
    const u = userEvent.setup();
    await u.click(await screen.findByRole("button", { name: "エージェントを作る" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).queryByLabelText("API キー")).toBeNull();
    await u.type(within(dialog).getByLabelText("名前"), "helper");
    await u.type(within(dialog).getByLabelText("表示名"), "お手伝い");
    await u.type(within(dialog).getByLabelText("指示文"), "調べ物をする");
    await u.click(within(dialog).getByRole("button", { name: "作る" }));
    await waitFor(() => expect(create).toHaveBeenCalledTimes(1));
    expect((create.mock.calls[0][0] as { body: unknown }).body).toEqual({
      name: "helper",
      displayName: "お手伝い",
      model: "claude-opus-5-5",
      effort: "high",
      instructions: "調べ物をする",
    });
    await waitFor(() => expect(list.mock.calls.length).toBeGreaterThan(1));
    const keys = invalidate.mock.calls.map((c) => (c[0] as { queryKey: unknown[] }).queryKey);
    expect(keys).toContainEqual(["members", ws]);
    expect(keys).toContainEqual(["mention-candidates", ws]);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(await screen.findByText("@helper")).toBeTruthy();
  });

  it("一覧に API キーの文字が出ない", async () => {
    setup(agentRoutes().routes);
    await screen.findByText("@coder");
    expect(screen.queryByText(/API キー/)).toBeNull();
  });

  it("編集のフォームにキーの欄が無く、PATCH の本文に apiKey が無い。名前は変えられない", async () => {
    const { routes } = agentRoutes();
    const patch = spy(routes, "PATCH", itemPath);
    setup(routes);
    const u = userEvent.setup();
    await u.click(await screen.findByRole("button", { name: "実装担当を編集" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).queryByLabelText("API キー")).toBeNull();
    expect(within(dialog).queryByLabelText("名前")).toBeNull();
    const display = within(dialog).getByLabelText("表示名");
    await u.clear(display);
    await u.type(display, "実装係");
    await u.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    const init = patch.mock.calls[0][0] as { params: { path: Record<string, string> }; body: Record<string, unknown> };
    expect(init.params.path.agentId).toBe(sampleAgents[0].id);
    expect(init.body).not.toHaveProperty("apiKey");
    expect(init.body.displayName).toBe("実装係");
    expect(await screen.findByText("実装係")).toBeTruthy();
  });

  it("削除は確認してから DELETE を呼び、エージェントとプロジェクトの参加者のキャッシュを取り直す", async () => {
    const { routes } = agentRoutes();
    const remove = spy(routes, "DELETE", itemPath);
    const { invalidate } = setup(routes);
    const u = userEvent.setup();
    await u.click(await screen.findByRole("button", { name: "実装担当を削除" }));
    const dialog = await screen.findByRole("dialog");
    expect(remove).not.toHaveBeenCalled();
    await u.click(within(dialog).getByRole("button", { name: "削除する" }));
    await waitFor(() => expect(remove).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(screen.queryByText("@coder")).toBeNull());
    const keys = invalidate.mock.calls.map((c) => (c[0] as { queryKey: unknown[] }).queryKey);
    expect(keys).toContainEqual(["agents", ws]);
    expect(keys).toContainEqual(["project", ws]);
    expect(keys).toContainEqual(["projects", ws]);
  });
});
