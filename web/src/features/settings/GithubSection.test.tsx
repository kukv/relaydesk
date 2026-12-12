import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { fakeApi, type FakeRoutes } from "../../testing/fakeApi";
import { githubRoutes } from "../../testing/githubRoutes";
import { sampleWorkspace } from "../../testing/samples";
import { GithubSection } from "./GithubSection";

const ws = sampleWorkspace.id;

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

const user = () => userEvent.setup();
const assign = vi.fn();

beforeEach(() => {
  vi.stubGlobal("location", { ...window.location, assign });
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  assign.mockReset();
});

describe("GithubSection", () => {
  it("インストールの一覧をアカウント名・種類・リポジトリの数で出す", async () => {
    setup(<GithubSection workspaceId={ws} />, githubRoutes().routes);
    expect(await screen.findByRole("heading", { name: "GitHub 連携" })).toBeTruthy();
    const list = await screen.findByRole("list", { name: "インストールの一覧" });
    const rows = within(list).getAllByRole("listitem");
    expect(rows[0].textContent).toContain("hanako");
    expect(rows[0].textContent).toContain("個人");
    expect(rows[0].textContent).toContain("リポジトリ 1 件");
    expect(rows[1].textContent).toContain("relaydesk-org");
    expect(rows[1].textContent).toContain("組織");
    expect(rows[1].textContent).toContain("リポジトリ 3 件");
  });

  it("管理者が「GitHub App をインストール」を押すと、返った URL へ移る", async () => {
    setup(<GithubSection workspaceId={ws} />, githubRoutes().routes);
    await user().click(await screen.findByRole("button", { name: "GitHub App をインストール" }));
    await waitFor(() =>
      expect(assign).toHaveBeenCalledWith("https://github.com/apps/relaydesk/installations/new"),
    );
  });

  it("管理者が「インストール済みのアカウントをつなぐ」を押すと、返った URL へ移る", async () => {
    setup(<GithubSection workspaceId={ws} />, githubRoutes().routes);
    await user().click(await screen.findByRole("button", { name: "インストール済みのアカウントをつなぐ" }));
    await waitFor(() => expect(assign).toHaveBeenCalledWith("https://github.com/login/oauth/authorize?client_id=x"));
  });

  it("管理者でなければボタンを出さない", async () => {
    setup(<GithubSection workspaceId={ws} />, githubRoutes({ canManage: false }).routes);
    expect(await screen.findByRole("list", { name: "インストールの一覧" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "GitHub App をインストール" })).toBeNull();
    expect(screen.queryByRole("button", { name: "インストール済みのアカウントをつなぐ" })).toBeNull();
  });

  it("インストールが無ければ「まだインストールされていません」", async () => {
    setup(<GithubSection workspaceId={ws} />, githubRoutes({ installations: [] }).routes);
    expect(await screen.findByText("まだインストールされていません")).toBeTruthy();
  });

  it("無効なら「この環境では GitHub 連携が設定されていません」", async () => {
    setup(<GithubSection workspaceId={ws} />, githubRoutes({ enabled: false }).routes);
    expect(await screen.findByText("この環境では GitHub 連携が設定されていません")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "GitHub App をインストール" })).toBeNull();
  });
});
