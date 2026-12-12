import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { fakeApi, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { githubRoutes, sampleCandidates } from "../../testing/githubRoutes";
import { sampleWorkspace } from "../../testing/samples";
import { GithubCallbackPage } from "./GithubCallbackPage";

const ws = sampleWorkspace.id;

type Params = { body?: unknown };

function spy(routes: FakeRoutes, method: keyof FakeRoutes, path: string) {
  const original = routes[method]?.[path] as FakeRoute;
  const fn = vi.fn(original);
  routes[method] = { ...routes[method], [path]: fn };
  return fn;
}

function failWith(routes: FakeRoutes, path: string, status: number): FakeRoutes {
  return {
    ...routes,
    POST: {
      ...routes.POST,
      [path]: () => {
        throw new ApiError(status, "error", "failed");
      },
    },
  };
}

function setup(
  props: { code?: string; installationId?: string },
  routes: FakeRoutes = githubRoutes().routes,
) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const invalidate = vi.spyOn(client, "invalidateQueries");
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  const onBound = vi.fn();
  const onBack = vi.fn();
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        <GithubCallbackPage {...props} onBound={onBound} onBack={onBack} />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  return { onBound, onBack, invalidate };
}

const user = () => userEvent.setup();
const rows = async () => within(await screen.findByRole("list", { name: "つなげるインストール" })).getAllByRole("listitem");

const noIntent = "インストールを始めた操作が見つかりません。GitHub 連携の設定からやり直してください";

afterEach(() => {
  cleanup();
});

describe("GithubCallbackPage", () => {
  it("code で oauth を 1 回だけ呼び、候補をアカウント名・種類で出す", async () => {
    const routes = githubRoutes().routes;
    const oauth = spy(routes, "POST", "/api/github/oauth");
    setup({ code: "x" }, routes);
    const list = await rows();
    expect(list.map((r) => r.textContent)).toEqual([
      expect.stringContaining("ichiro"),
      expect.stringContaining("relaydesk-org"),
      expect.stringContaining("hanako"),
      expect.stringContaining("other-org"),
    ]);
    expect(list[0].textContent).toContain("個人");
    expect(list[1].textContent).toContain("組織");
    expect(oauth).toHaveBeenCalledTimes(1);
    expect((oauth.mock.calls[0][0] as Params).body).toEqual({ code: "x" });
  });

  it("installation_id がつなげる候補にあれば、その行を先頭に出す", async () => {
    setup({ code: "x", installationId: "7" });
    const list = await rows();
    expect(list[0].textContent).toContain("relaydesk-org");
    expect(list[1].textContent).toContain("ichiro");
  });

  it("installation_id が結ばれている候補なら、並びを変えない", async () => {
    setup({ code: "x", installationId: "9" });
    const list = await rows();
    expect(list[0].textContent).toContain("ichiro");
  });

  it("「つなぐ」で installations を呼び、成功したら GitHub 連携を取り直してワークスペースへ移る", async () => {
    const routes = githubRoutes().routes;
    const install = spy(routes, "POST", "/api/github/installations");
    const { onBound, invalidate } = setup({ code: "x", installationId: "7" }, routes);
    const [first] = await rows();
    // installation_id だけではつながない
    expect(install).not.toHaveBeenCalled();
    await user().click(within(first).getByRole("button", { name: "つなぐ" }));
    await waitFor(() => expect(onBound).toHaveBeenCalledWith(ws));
    expect((install.mock.calls[0][0] as Params).body).toEqual({ installationId: 7 });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ["github", ws] });
  });

  it("結ばれている候補は押せず、どこにつながっているかを出す", async () => {
    setup({ code: "x" });
    const list = await rows();
    expect(list[2].textContent).toContain("このワークスペースにつながっています");
    expect((within(list[2]).getByRole("button", { name: "つなぐ" }) as HTMLButtonElement).disabled).toBe(true);
    expect(list[3].textContent).toContain("ほかのワークスペースにつながっています");
    expect((within(list[3]).getByRole("button", { name: "つなぐ" }) as HTMLButtonElement).disabled).toBe(true);
    expect((within(list[0]).getByRole("button", { name: "つなぐ" }) as HTMLButtonElement).disabled).toBe(false);
  });

  it("候補が空なら、承認待ちのときのやり直し方を出す", async () => {
    setup({ code: "x" }, githubRoutes({ candidates: [] }).routes);
    expect(
      await screen.findByText(
        "つなげるインストールがありません。組織の承認待ちなら、承認の後に『インストール済みのアカウントをつなぐ』からやり直してください",
      ),
    ).toBeTruthy();
  });

  it("oauth の 400 は、始めた操作が見つからない文", async () => {
    setup({ code: "x" }, failWith(githubRoutes().routes, "/api/github/oauth", 400));
    expect(await screen.findByText(noIntent)).toBeTruthy();
  });

  it("code が無ければ oauth を呼ばず、400 と同じ案内", async () => {
    const routes = githubRoutes().routes;
    const oauth = spy(routes, "POST", "/api/github/oauth");
    setup({}, routes);
    expect(await screen.findByText(noIntent)).toBeTruthy();
    expect(oauth).not.toHaveBeenCalled();
  });

  it("つなぐ先のワークスペースの名前を出す。名前を読めなければ名前なしの文にする", async () => {
    setup({ code: "x" });
    expect(await screen.findByText("「開発チーム」につなぐインストールを選んでください")).toBeTruthy();
    cleanup();
    const routes = githubRoutes().routes;
    routes.GET = {
      ...routes.GET,
      "/api/workspaces/{workspaceId}": () => {
        throw new ApiError(404, "not_found", "not found");
      },
    };
    setup({ code: "x" }, routes);
    expect(await screen.findByText("ワークスペースにつなぐインストールを選んでください")).toBeTruthy();
  });

  it("つなげる候補が 1 つも無くても、ワークスペースへ戻れる", async () => {
    const candidates = sampleCandidates.filter((c) => c.boundHere || c.boundElsewhere);
    const { onBack } = setup({ code: "x" }, githubRoutes({ candidates }).routes);
    await rows();
    await user().click(screen.getByRole("button", { name: "ワークスペースへ戻る" }));
    expect(onBack).toHaveBeenCalled();
  });

  it.each([
    [400, noIntent],
    [403, "この GitHub アカウントからはこのインストールにアクセスできません"],
    [409, "このインストールはほかのワークスペースにつながっています"],
  ])("installations の %i はそれぞれの文を出す", async (status, message) => {
    const { onBound } = setup({ code: "x" }, failWith(githubRoutes().routes, "/api/github/installations", status));
    const [first] = await rows();
    await user().click(within(first).getByRole("button", { name: "つなぐ" }));
    expect(await screen.findByText(message)).toBeTruthy();
    expect(onBound).not.toHaveBeenCalled();
    // 失敗したら、ここからワークスペースへ戻れる
    expect(screen.getByRole("button", { name: "ワークスペースへ戻る" })).toBeTruthy();
  });

  it("installations の 5xx でも、失敗の文と戻るボタンを出す", async () => {
    setup({ code: "x" }, failWith(githubRoutes().routes, "/api/github/installations", 500));
    const [first] = await rows();
    await user().click(within(first).getByRole("button", { name: "つなぐ" }));
    expect(await screen.findByText("つなげませんでした。時間をおいてもう一度試してください")).toBeTruthy();
    expect(screen.getByRole("button", { name: "ワークスペースへ戻る" })).toBeTruthy();
  });
});
