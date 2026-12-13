import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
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

/** React Query のミューテーションのキャッシュに、送ったキーの文字列が残っているか。 */
function keyRemains(client: QueryClient, key: string): boolean {
  return client
    .getMutationCache()
    .getAll()
    .some((m) => JSON.stringify(m.state.variables ?? null).includes(key));
}

afterEach(() => {
  cleanup();
});

describe("AgentsPage のトークンの上限", () => {
  const putPath = "/api/workspaces/{workspaceId}/agent-settings";

  it("管理者は上限を保存できる。範囲外(99,999)では保存を押せない", async () => {
    const { routes } = agentRoutes();
    const put = spy(routes, "PUT", putPath);
    setup(routes);
    const u = userEvent.setup();
    const input = (await screen.findByRole("textbox", { name: "run ごとのトークンの上限" })) as HTMLInputElement;
    expect(input.value).toBe("1000000");
    const save = screen.getByRole("button", { name: "保存" }) as HTMLButtonElement;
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
    expect((put.mock.calls[0][0] as { body: unknown }).body).toEqual({ runTokenLimit: 2000000 });
    await waitFor(() => expect((screen.getByRole("textbox", { name: "run ごとのトークンの上限" }) as HTMLInputElement).value).toBe("2000000"));
  });

  it("管理者でなければ入力が無く、値を読むだけ", async () => {
    setup(agentRoutes({ canManage: false }).routes);
    expect(await screen.findByText("1,000,000 トークン")).toBeTruthy();
    expect(screen.queryByRole("textbox", { name: "run ごとのトークンの上限" })).toBeNull();
  });
});

describe("AgentsPage", () => {
  it("一覧に表示名・@名前・モデル・キーの状態を出す", async () => {
    setup(agentRoutes().routes);
    const list = await screen.findByRole("list", { name: "エージェントの一覧" });
    const rows = within(list).getAllByRole("listitem");
    expect(rows[0].textContent).toContain("実装担当");
    expect(rows[0].textContent).toContain("@coder");
    expect(rows[0].textContent).toContain("claude-opus-5-5");
    expect(rows[0].textContent).toContain("設定済み");
    expect(rows[1].textContent).toContain("未設定");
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
      await screen.findByText("暗号化の鍵(SECRET_ENCRYPTION_KEY)が設定されていないため、エージェントを使えません"),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "エージェントを作る" })).toBeNull();
  });

  it("作成のフォームの本文に apiKey が入り、成功後に一覧と関連のキャッシュを取り直す", async () => {
    const { routes } = agentRoutes({ agents: [] });
    const create = spy(routes, "POST", listPath);
    const list = spy(routes, "GET", listPath);
    const { client, invalidate } = setup(routes);
    const u = userEvent.setup();
    await u.click(await screen.findByRole("button", { name: "エージェントを作る" }));
    const dialog = await screen.findByRole("dialog");
    const key = within(dialog).getByLabelText("API キー") as HTMLInputElement;
    expect(key.type).toBe("password");
    await u.type(within(dialog).getByLabelText("名前"), "helper");
    await u.type(within(dialog).getByLabelText("表示名"), "お手伝い");
    await u.type(within(dialog).getByLabelText("指示文"), "調べ物をする");
    await u.type(key, "sk-ant-example");
    await u.click(within(dialog).getByRole("button", { name: "作る" }));
    await waitFor(() => expect(create).toHaveBeenCalledTimes(1));
    expect((create.mock.calls[0][0] as { body: unknown }).body).toEqual({
      name: "helper",
      displayName: "お手伝い",
      model: "claude-opus-5-5",
      instructions: "調べ物をする",
      apiKey: "sk-ant-example",
    });
    await waitFor(() => expect(list.mock.calls.length).toBeGreaterThan(1));
    const keys = invalidate.mock.calls.map((c) => (c[0] as { queryKey: unknown[] }).queryKey);
    expect(keys).toContainEqual(["members", ws]);
    expect(keys).toContainEqual(["mention-candidates", ws]);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(await screen.findByText("@helper")).toBeTruthy();
    // 成功したら、送ったキーをミューテーションの状態に残さない。
    await waitFor(() => expect(keyRemains(client, "sk-ant-example")).toBe(false));
  });

  it("編集でキーの欄が空なら、PATCH の本文に apiKey が無い。名前は変えられない", async () => {
    const { routes } = agentRoutes();
    const patch = spy(routes, "PATCH", itemPath);
    setup(routes);
    const u = userEvent.setup();
    await u.click(await screen.findByRole("button", { name: "実装担当を編集" }));
    const dialog = await screen.findByRole("dialog");
    const key = within(dialog).getByLabelText("API キー") as HTMLInputElement;
    expect(key.value).toBe("");
    expect(within(dialog).getByText("変えるときだけ入力")).toBeTruthy();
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

  it("編集でキーを入れると、本文に apiKey が入る", async () => {
    const { routes } = agentRoutes();
    const patch = spy(routes, "PATCH", itemPath);
    const { client } = setup(routes);
    const u = userEvent.setup();
    await u.click(await screen.findByRole("button", { name: "レビュー担当を編集" }));
    const dialog = await screen.findByRole("dialog");
    await u.type(within(dialog).getByLabelText("API キー"), "sk-ant-new");
    await u.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect((patch.mock.calls[0][0] as { body: Record<string, unknown> }).body.apiKey).toBe("sk-ant-new");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() => expect(keyRemains(client, "sk-ant-new")).toBe(false));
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
