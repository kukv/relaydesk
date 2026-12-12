import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { fakeApi, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { githubRoutes, sampleApp } from "../../testing/githubRoutes";
import { sampleWorkspace } from "../../testing/samples";
import { GithubSection } from "./GithubSection";

const ws = sampleWorkspace.id;
const manifestPath = "/api/workspaces/{workspaceId}/github/app-manifest";
const appPath = "/api/workspaces/{workspaceId}/github/app";
const deleteText =
  "relaydesk から App の登録を消します。GitHub の App は残るので、GitHub の App の設定から消してください。紐づいた PR と履歴は残ります";

type Params = { params: { path: Record<string, string> }; body?: unknown };

function spy(routes: FakeRoutes, method: keyof FakeRoutes, path: string) {
  const fn = vi.fn(routes[method]?.[path] as FakeRoute);
  routes[method] = { ...routes[method], [path]: fn };
  return fn;
}

const user = () => userEvent.setup();

function setup(ui: ReactNode, routes: FakeRoutes) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        {ui}
      </AppContextProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
});

describe("GithubSection", () => {
  it("インストールの一覧をアカウント名・種類で出す", async () => {
    setup(<GithubSection workspaceId={ws} />, githubRoutes().routes);
    expect(await screen.findByRole("heading", { name: "GitHub 連携" })).toBeTruthy();
    const list = await screen.findByRole("list", { name: "インストールの一覧" });
    const rows = within(list).getAllByRole("listitem");
    expect(rows[0].textContent).toContain("hanako");
    expect(rows[0].textContent).toContain("個人");
    expect(rows[1].textContent).toContain("relaydesk-org");
    expect(rows[1].textContent).toContain("組織");
  });

  it("インストールが無ければ「まだインストールされていません」", async () => {
    setup(<GithubSection workspaceId={ws} />, githubRoutes({ installations: [] }).routes);
    expect(await screen.findByText("まだインストールされていません")).toBeTruthy();
  });

  it("無効なら「この環境では GitHub 連携が設定されていません」", async () => {
    setup(<GithubSection workspaceId={ws} />, githubRoutes({ enabled: false }).routes);
    expect(await screen.findByText("この環境では GitHub 連携が設定されていません")).toBeTruthy();
  });

  it("App があるとき、名前のリンク・持ち主・インストールの一覧・「組織に入れる」を出す", async () => {
    setup(<GithubSection workspaceId={ws} />, githubRoutes().routes);
    const name = await screen.findByRole("link", { name: sampleApp.name });
    expect(name.getAttribute("href")).toBe(sampleApp.url);
    expect(screen.getByText(sampleApp.owner, { exact: false })).toBeTruthy();
    expect(screen.getByRole("list", { name: "インストールの一覧" })).toBeTruthy();
    expect(screen.getByRole("link", { name: "組織に入れる" }).getAttribute("href")).toBe(sampleApp.installUrl);
    expect(screen.getByRole("button", { name: "登録を消す" })).toBeTruthy();
  });

  it("App があっても、管理者でなければ操作を出さない", async () => {
    setup(<GithubSection workspaceId={ws} />, githubRoutes({ canManage: false }).routes);
    expect(await screen.findByRole("link", { name: sampleApp.name })).toBeTruthy();
    expect(screen.queryByRole("link", { name: "組織に入れる" })).toBeNull();
    expect(screen.queryByRole("button", { name: "登録を消す" })).toBeNull();
  });

  it("「登録を消す」で確認ダイアログを開き、確定で DELETE を呼んで作成のフォームに戻る", async () => {
    const { routes } = githubRoutes();
    const remove = spy(routes, "DELETE", appPath);
    setup(<GithubSection workspaceId={ws} />, routes);
    await user().click(await screen.findByRole("button", { name: "登録を消す" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(deleteText)).toBeTruthy();
    expect(remove).not.toHaveBeenCalled();
    await user().click(within(dialog).getByRole("button", { name: "登録を消す" }));
    await waitFor(() => expect(remove).toHaveBeenCalledTimes(1));
    expect((remove.mock.calls[0][0] as Params).params.path.workspaceId).toBe(ws);
    expect(await screen.findByRole("button", { name: "GitHub で作成" })).toBeTruthy();
    expect(screen.queryByRole("dialog")).toBeNull();
    // 押したボタンは消えるので、フォーカスは見出しへ移す
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("heading", { name: "GitHub 連携" })));
  });

  it("ほかで消されていた(404)なら、ダイアログを閉じて連携を取り直す", async () => {
    const { routes, state } = githubRoutes();
    routes.DELETE = {
      [appPath]: () => {
        state.app = undefined;
        throw new ApiError(404, "not_found", "not found");
      },
    };
    setup(<GithubSection workspaceId={ws} />, routes);
    await user().click(await screen.findByRole("button", { name: "登録を消す" }));
    const dialog = await screen.findByRole("dialog");
    await user().click(within(dialog).getByRole("button", { name: "登録を消す" }));
    expect(await screen.findByRole("button", { name: "GitHub で作成" })).toBeTruthy();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("確認ダイアログを取り消すと DELETE を呼ばない", async () => {
    const { routes } = githubRoutes();
    const remove = spy(routes, "DELETE", appPath);
    setup(<GithubSection workspaceId={ws} />, routes);
    await user().click(await screen.findByRole("button", { name: "登録を消す" }));
    const dialog = await screen.findByRole("dialog");
    await user().click(within(dialog).getByRole("button", { name: "キャンセル" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(remove).not.toHaveBeenCalled();
  });

  it("App が無いとき、管理者でなければ「GitHub App はまだ作られていません」", async () => {
    setup(<GithubSection workspaceId={ws} />, githubRoutes({ app: null, canManage: false }).routes);
    expect(await screen.findByText("GitHub App はまだ作られていません")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "GitHub で作成" })).toBeNull();
  });

  it("組織名を入れると、名前の既定値が relaydesk-{組織名} になる。名前を書き換えた後は追従しない", async () => {
    setup(<GithubSection workspaceId={ws} submitManifest={vi.fn()} />, githubRoutes({ app: null }).routes);
    const u = user();
    const org = await screen.findByRole("textbox", { name: "組織名" });
    const name = screen.getByRole("textbox", { name: "App の名前" }) as HTMLInputElement;
    await u.type(org, "your-org");
    expect(name.value).toBe("relaydesk-your-org");
    await u.clear(name);
    await u.type(name, "my-app");
    await u.type(org, "2");
    expect(name.value).toBe("my-app");
  });

  it("「GitHub で作成」で app-manifest を呼び、返った url・manifest で submitManifest を呼ぶ", async () => {
    const { routes } = githubRoutes({ app: null });
    const start = spy(routes, "POST", manifestPath);
    const submit = vi.fn();
    setup(<GithubSection workspaceId={ws} submitManifest={submit} />, routes);
    const u = user();
    await u.type(await screen.findByRole("textbox", { name: "組織名" }), "your-org");
    await u.click(screen.getByRole("button", { name: "GitHub で作成" }));
    await waitFor(() => expect(submit).toHaveBeenCalledTimes(1));
    expect((start.mock.calls[0][0] as Params).body).toEqual({
      accountType: "Organization",
      organization: "your-org",
      name: "relaydesk-your-org",
    });
    expect(submit).toHaveBeenCalledWith(
      "https://github.com/organizations/your-org/settings/apps/new?state=sample-state",
      '{"name":"relaydesk-your-org","url":"https://example.com"}',
    );
  });

  it("個人を選ぶと組織名を出さず、名前は空から入れる", async () => {
    const { routes } = githubRoutes({ app: null });
    const start = spy(routes, "POST", manifestPath);
    setup(<GithubSection workspaceId={ws} submitManifest={vi.fn()} />, routes);
    const u = user();
    await u.click(await screen.findByRole("radio", { name: "個人" }));
    expect(screen.queryByRole("textbox", { name: "組織名" })).toBeNull();
    const name = screen.getByRole("textbox", { name: "App の名前" }) as HTMLInputElement;
    expect(name.value).toBe("");
    await u.type(name, "your-app");
    await u.click(screen.getByRole("button", { name: "GitHub で作成" }));
    await waitFor(() => expect(start).toHaveBeenCalledTimes(1));
    expect((start.mock.calls[0][0] as Params).body).toEqual({ accountType: "User", name: "your-app" });
  });

  it("名前が空なら送れない", async () => {
    const { routes } = githubRoutes({ app: null });
    const start = spy(routes, "POST", manifestPath);
    setup(<GithubSection workspaceId={ws} submitManifest={vi.fn()} />, routes);
    const u = user();
    await u.type(await screen.findByRole("textbox", { name: "組織名" }), "your-org");
    const name = screen.getByRole("textbox", { name: "App の名前" });
    await u.clear(name);
    await u.type(name, "   ");
    const button = screen.getByRole("button", { name: "GitHub で作成" }) as HTMLButtonElement;
    expect(button.disabled).toBe(true);
    await u.click(button);
    expect(start).not.toHaveBeenCalled();
  });

  it("名前が 34 文字を超えると「34 文字まで」を出して送れない(文字は前後の空白を除いて数える)", async () => {
    const { routes } = githubRoutes({ app: null });
    const start = spy(routes, "POST", manifestPath);
    setup(<GithubSection workspaceId={ws} submitManifest={vi.fn()} />, routes);
    const u = user();
    const org = await screen.findByRole("textbox", { name: "組織名" });
    const name = screen.getByRole("textbox", { name: "App の名前" });
    const button = () => screen.getByRole("button", { name: "GitHub で作成" }) as HTMLButtonElement;
    const note = () => {
      const id = name.getAttribute("aria-describedby");
      return id === null ? null : document.getElementById(id)?.textContent;
    };
    // 既定の relaydesk-{組織名} が 35 文字になる
    await u.type(org, "a".repeat(25));
    expect(note()).toBe("34 文字まで");
    expect(name.getAttribute("aria-invalid")).toBe("true");
    expect(button().disabled).toBe(true);
    await u.click(button());
    expect(start).not.toHaveBeenCalled();

    // 34 文字ちょうど(絵文字も 1 文字、前後の空白は数えない)なら送れる
    await u.clear(name);
    await u.type(name, ` ${"😀".repeat(34)} `);
    expect(note()).toBeNull();
    expect(button().disabled).toBe(false);
  });
});
