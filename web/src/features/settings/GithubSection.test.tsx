import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it } from "vitest";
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

afterEach(() => {
  cleanup();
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

  it("インストールが無ければ「まだインストールされていません」", async () => {
    setup(<GithubSection workspaceId={ws} />, githubRoutes({ installations: [] }).routes);
    expect(await screen.findByText("まだインストールされていません")).toBeTruthy();
  });

  it("無効なら「この環境では GitHub 連携が設定されていません」", async () => {
    setup(<GithubSection workspaceId={ws} />, githubRoutes({ enabled: false }).routes);
    expect(await screen.findByText("この環境では GitHub 連携が設定されていません")).toBeTruthy();
  });
});
