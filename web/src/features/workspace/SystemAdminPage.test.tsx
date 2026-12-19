import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import { AppContextProvider } from "../../app/AppProviders";
import type { Auth } from "../../app/auth";
import { clearNotice } from "../../app/notice";
import { fakeApi, type FakeRoutes } from "../../testing/fakeApi";
import { SystemAdminPage } from "./SystemAdminPage";

const hanako = { id: "u-hanako", displayName: "佐藤 花子", email: "hanako@example.com", disabled: false };
const ichiro = { id: "u-ichiro", displayName: "鈴木 一郎", email: "ichiro@example.com", disabled: true };
const taro = {
  id: "u-taro",
  displayName: "田中 太郎",
  email: "taro@example.com",
  disabledAt: "2026-12-10T09:00:00Z",
};

function renderPage(routes: FakeRoutes) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  render(
    <QueryClientProvider client={queryClient}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        <SystemAdminPage meId={hanako.id} onBack={() => {}} onOpenWorkspace={() => {}} />
      </AppContextProvider>
    </QueryClientProvider>,
  );
}

function server(disabledUsers = [taro]) {
  const state = { disabledUsers: [...disabledUsers] };
  const disable = vi.fn((init: unknown) => {
    const email = (init as { body: { email: string } }).body.email;
    state.disabledUsers.push({ ...taro, id: "u-new", displayName: "新しい人", email });
    return { data: state.disabledUsers.at(-1) };
  });
  const enable = vi.fn((init: unknown) => {
    const id = (init as { params: { path: { userId: string } } }).params.path.userId;
    state.disabledUsers = state.disabledUsers.filter((u) => u.id !== id);
    return {};
  });
  const routes: FakeRoutes = {
    GET: {
      "/api/system/admins": () => ({ data: [hanako, ichiro] }),
      "/api/system/disabled-users": () => ({ data: [...state.disabledUsers] }),
    },
    POST: { "/api/system/disabled-users": disable },
    DELETE: { "/api/system/disabled-users/{userId}": enable },
  };
  return { routes, disable, enable };
}

afterEach(() => {
  cleanup();
  clearNotice();
});

describe("SystemAdminPage の無効の利用者", () => {
  it("無効の利用者の一覧を出し、無効の管理者には「無効」を付ける", async () => {
    renderPage(server().routes);
    expect(await screen.findByText("田中 太郎")).toBeTruthy();
    const section = screen.getByRole("region", { name: "無効の利用者" });
    expect(within(section).getByText("taro@example.com")).toBeTruthy();
    const ichiroRow = screen.getByText("鈴木 一郎").closest("li")!;
    expect(within(ichiroRow).getByText("無効")).toBeTruthy();
    const hanakoRow = screen.getByText("佐藤 花子").closest("li")!;
    expect(within(hanakoRow).queryByText("無効")).toBeNull();
  });

  it("無効の利用者がいなければ空の表示を出す", async () => {
    renderPage(server([]).routes);
    expect(await screen.findByText("無効の利用者はいません")).toBeTruthy();
  });

  it("メールアドレスで無効にする。確認のダイアログを経て、一覧を取り直す", async () => {
    const { routes, disable } = server();
    renderPage(routes);
    await userEvent.type(await screen.findByLabelText("無効にするメールアドレス"), " new@example.com ");
    await userEvent.click(screen.getByRole("button", { name: "無効にする" }));
    const dialog = await screen.findByRole("dialog", { name: "利用者を無効にしますか" });
    // 確認するまでは呼ばない
    expect(disable).not.toHaveBeenCalled();
    expect(within(dialog).getByText(/new@example\.com/)).toBeTruthy();
    await userEvent.click(within(dialog).getByRole("button", { name: "無効にする" }));
    await waitFor(() => expect(disable).toHaveBeenCalledWith({ body: { email: "new@example.com" } }));
    expect(await screen.findByText("新しい人")).toBeTruthy();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("確認でキャンセルすると無効にしない", async () => {
    const { routes, disable } = server();
    renderPage(routes);
    await userEvent.type(await screen.findByLabelText("無効にするメールアドレス"), "new@example.com");
    await userEvent.click(screen.getByRole("button", { name: "無効にする" }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "キャンセル" }));
    expect(disable).not.toHaveBeenCalled();
  });

  it.each([
    [400, "自分自身は無効にできません"],
    [404, "このメールアドレスの利用者が見つかりません"],
    [409, "最後の有効なシステム管理者は無効にできません"],
  ])("無効にできなかったとき(%i)はダイアログに理由を出す", async (status, text) => {
    const { routes } = server();
    routes.POST!["/api/system/disabled-users"] = () => {
      throw new ApiError(status, "x", "x");
    };
    renderPage(routes);
    await userEvent.type(await screen.findByLabelText("無効にするメールアドレス"), "new@example.com");
    await userEvent.click(screen.getByRole("button", { name: "無効にする" }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "無効にする" }));
    expect((await within(dialog).findByRole("alert")).textContent).toContain(text);
  });

  it("閉じて開き直したとき、前回のエラー表示を残さない", async () => {
    const { routes } = server();
    routes.POST!["/api/system/disabled-users"] = () => {
      throw new ApiError(404, "not_found", "x");
    };
    renderPage(routes);
    await userEvent.type(await screen.findByLabelText("無効にするメールアドレス"), "new@example.com");
    await userEvent.click(screen.getByRole("button", { name: "無効にする" }));
    let dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "無効にする" }));
    await within(dialog).findByRole("alert");
    await userEvent.click(within(dialog).getByRole("button", { name: "キャンセル" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await userEvent.click(screen.getByRole("button", { name: "無効にする" }));
    dialog = await screen.findByRole("dialog");
    expect(within(dialog).queryByRole("alert")).toBeNull();
  });

  it("「有効に戻す」で有効に戻し、一覧から消える", async () => {
    const { routes, enable } = server();
    renderPage(routes);
    await userEvent.click(await screen.findByRole("button", { name: "田中 太郎 を有効に戻す" }));
    await waitFor(() => expect(enable).toHaveBeenCalledWith({ params: { path: { userId: taro.id } } }));
    expect(await screen.findByText("無効の利用者はいません")).toBeTruthy();
  });
});
