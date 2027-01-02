import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { fakeApi, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { sampleServiceAccounts, sampleWorkspace } from "../../testing/samples";
import { settingsRoutes } from "../../testing/settingsRoutes";
import { SettingsLayout } from "./SettingsLayout";

const ws = sampleWorkspace.id;
const [scanner, removed] = sampleServiceAccounts;
const listPath = "/api/workspaces/{workspaceId}/service-accounts";
const itemPath = "/api/workspaces/{workspaceId}/service-accounts/{serviceAccountId}";

type Params = { params: { path: Record<string, string> }; body?: unknown };

function spy(routes: FakeRoutes, method: keyof FakeRoutes, path: string) {
  const fn = vi.fn(routes[method]?.[path] as FakeRoute);
  routes[method] = { ...routes[method], [path]: fn };
  return fn;
}
const sent = (fn: ReturnType<typeof spy>) => fn.mock.calls[0][0] as Params;

function setup(routes: FakeRoutes) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const invalidate = vi.spyOn(client, "invalidateQueries");
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        <SettingsLayout workspaceId={ws} section="service-accounts" onNavigate={vi.fn()} />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  const invalidated = () => invalidate.mock.calls.map(([f]) => f?.queryKey);
  return { u: userEvent.setup(), invalidated };
}

const list = () => screen.findByRole("list", { name: "サービスアカウントの一覧" });

afterEach(cleanup);

describe("サービスアカウントの設定", () => {
  it("今いるものだけを名前と説明で出し、削除済みは出さない", async () => {
    setup(settingsRoutes().routes);
    const rows = within(await list());
    expect(rows.getByText(scanner.name)).toBeTruthy();
    expect(rows.getByText(scanner.description)).toBeTruthy();
    expect(rows.queryByText(removed.name)).toBeNull();
  });

  it("1 つも無ければ、無いことを出す(削除済みだけのときも)", async () => {
    setup(settingsRoutes({ serviceAccounts: [removed] }).routes);
    expect(await screen.findByText("サービスアカウントはまだありません")).toBeTruthy();
  });

  it("管理者は名前と説明で作れて、一覧とメンバーを取り直す", async () => {
    const { routes } = settingsRoutes();
    const post = spy(routes, "POST", listPath);
    const { u, invalidated } = setup(routes);
    await u.click(await screen.findByRole("button", { name: "サービスアカウントを作る" }));
    const dialog = within(await screen.findByRole("dialog", { name: "サービスアカウントを作る" }));
    await u.type(dialog.getByRole("textbox", { name: "名前" }), " 監視 ");
    await u.type(dialog.getByRole("textbox", { name: "説明" }), "死活監視");
    await u.click(dialog.getByRole("button", { name: "作る" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(sent(post).body).toEqual({ name: "監視", description: "死活監視" });
    expect(await within(await list()).findByText("監視")).toBeTruthy();
    expect(invalidated()).toEqual(expect.arrayContaining([["service-accounts", ws], ["members", ws]]));
  });

  it("名前が空白だけなら「作る」を押せない", async () => {
    const { u } = setup(settingsRoutes().routes);
    await u.click(await screen.findByRole("button", { name: "サービスアカウントを作る" }));
    const dialog = within(await screen.findByRole("dialog"));
    const submit = dialog.getByRole("button", { name: "作る" }) as HTMLButtonElement;
    await u.type(dialog.getByRole("textbox", { name: "名前" }), "  ");
    expect(submit.disabled).toBe(true);
    await u.type(dialog.getByRole("textbox", { name: "名前" }), "監視");
    expect(submit.disabled).toBe(false);
  });

  it("同じ名前(409)ならダイアログに出して入力を残し、閉じて開き直すと消える", async () => {
    const { u } = setup(settingsRoutes().routes);
    await u.click(await screen.findByRole("button", { name: "サービスアカウントを作る" }));
    const dialog = within(await screen.findByRole("dialog"));
    const name = dialog.getByRole("textbox", { name: "名前" }) as HTMLInputElement;
    await u.type(name, scanner.name);
    await u.click(dialog.getByRole("button", { name: "作る" }));
    expect(await dialog.findByText("この名前は使えません。同じ名前のサービスアカウントがあるか、予約された名前です")).toBeTruthy();
    expect(name.value).toBe(scanner.name);
    await u.click(dialog.getByRole("button", { name: "キャンセル" }));
    await u.click(screen.getByRole("button", { name: "サービスアカウントを作る" }));
    await screen.findByRole("dialog");
    expect(screen.queryByText("この名前は使えません。同じ名前のサービスアカウントがあるか、予約された名前です")).toBeNull();
  });

  it("管理者は名前と説明を変えられる", async () => {
    const { routes } = settingsRoutes();
    const patch = spy(routes, "PATCH", itemPath);
    const { u } = setup(routes);
    await u.click(await screen.findByRole("button", { name: `${scanner.name}を編集` }));
    const dialog = within(await screen.findByRole("dialog", { name: "サービスアカウントを編集" }));
    const name = dialog.getByRole("textbox", { name: "名前" }) as HTMLInputElement;
    expect(name.value).toBe(scanner.name);
    await u.clear(name);
    await u.type(name, "検知");
    await u.clear(dialog.getByRole("textbox", { name: "説明" }));
    await u.click(dialog.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(sent(patch).params.path).toEqual({ workspaceId: ws, serviceAccountId: scanner.id });
    expect(sent(patch).body).toEqual({ name: "検知", description: "" });
    expect(await within(await list()).findByText("検知")).toBeTruthy();
  });

  it("管理者は確かめてから削除でき、プロジェクトも取り直す", async () => {
    const { routes } = settingsRoutes();
    const del = spy(routes, "DELETE", itemPath);
    const { u, invalidated } = setup(routes);
    await u.click(await screen.findByRole("button", { name: `${scanner.name}を削除` }));
    const dialog = await screen.findByRole("dialog", { name: "サービスアカウントを削除しますか" });
    expect(dialog.textContent).toContain(
      `${scanner.name} を削除します。プロジェクトの参加者からも外れます。過去のタスクやコメントの名前は残ります。元には戻せません`,
    );
    expect(del).not.toHaveBeenCalled();
    await u.click(within(dialog).getByRole("button", { name: "削除する" }));
    expect(await screen.findByText("サービスアカウントはまだありません")).toBeTruthy();
    expect(sent(del).params.path).toEqual({ workspaceId: ws, serviceAccountId: scanner.id });
    expect(invalidated()).toEqual(expect.arrayContaining([["service-accounts", ws], ["members", ws], ["projects", ws]]));
  });

  it("管理者でなければ一覧だけで、操作は出ない", async () => {
    setup(settingsRoutes({ role: "member" }).routes);
    const rows = within(await list());
    expect(rows.getByText(scanner.name)).toBeTruthy();
    expect(rows.queryByRole("button")).toBeNull();
    expect(screen.queryByRole("button", { name: "サービスアカウントを作る" })).toBeNull();
  });
});
