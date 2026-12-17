import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { clearNotice, useNotice } from "../../app/notice";
import { fakeApi, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { githubRoutes, sampleApp, sampleReviewApps, sampleReviewerApp } from "../../testing/githubRoutes";
import { sampleWorkspace } from "../../testing/samples";
import { GithubSection } from "./GithubSection";

const ws = sampleWorkspace.id;
const manifestPath = "/api/workspaces/{workspaceId}/github/app-manifest";
const appPath = "/api/workspaces/{workspaceId}/github/app";
const reviewAppsPath = "/api/workspaces/{workspaceId}/github/review-apps";
const reviewAppPath = "/api/workspaces/{workspaceId}/github/review-apps/{userId}";
const deleteText =
  "relaydesk から App の登録を消します。GitHub の App は残るので、GitHub の App の設定から消してください。紐づいた PR と履歴は残ります";

type Params = { params: { path: Record<string, string> }; body?: unknown };

function spy(routes: FakeRoutes, method: keyof FakeRoutes, path: string) {
  const fn = vi.fn(routes[method]?.[path] as FakeRoute);
  routes[method] = { ...routes[method], [path]: fn };
  return fn;
}

const user = () => userEvent.setup();

function Notice() {
  return <p data-testid="notice">{useNotice()?.message}</p>;
}
const notice = () => screen.getByTestId("notice").textContent;

function setup(ui: ReactNode, routes: FakeRoutes) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        {ui}
        <Notice />
      </AppContextProvider>
    </QueryClientProvider>,
  );
}

afterEach(() => {
  cleanup();
  clearNotice();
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
    expect(screen.getByText(`持ち主: ${sampleApp.owner}`, { exact: false })).toBeTruthy();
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

  it("レビュー用の App があるときだけ、削除の確認で、その登録は残ることを伝える", async () => {
    const reviewerKept = "レビュー用の App の登録は残ります。同じ持ち主で App を登録し直すと、また使えます";
    const openDialog = async () => {
      const section = await screen.findByRole("region", { name: "GitHub 連携" });
      await user().click(within(section).getByRole("button", { name: "登録を消す" }));
      return screen.findByRole("dialog");
    };
    setup(<GithubSection workspaceId={ws} />, githubRoutes().routes);
    expect(within(await openDialog()).queryByText(/レビュー用の App/)).toBeNull();
    cleanup();

    setup(<GithubSection workspaceId={ws} />, githubRoutes({ reviewerApp: sampleReviewerApp }).routes);
    const dialog = await openDialog();
    expect(within(dialog).getByText(deleteText)).toBeTruthy();
    expect(within(dialog).getByText(reviewerKept)).toBeTruthy();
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

describe("レビューを読む App", () => {
  const list = () => screen.findByRole("list", { name: "レビューを読む App の一覧" });
  // 「App の名前」の欄はレビュー用の App の作成のフォームにもあるので、この節の中で探す
  const field = async () =>
    within(await screen.findByRole("region", { name: "レビューを読む App" })).getByRole<HTMLInputElement>("textbox", {
      name: "App の名前",
    });
  const addButton = () => screen.getByRole("button", { name: "追加" }) as HTMLButtonElement;
  const emptyText = "まだありません。ボットのレビューはエージェントに渡りません";

  it("許可した App の一覧を出す", async () => {
    setup(<GithubSection workspaceId={ws} />, githubRoutes({ reviewApps: sampleReviewApps }).routes);
    expect(await screen.findByRole("heading", { name: "レビューを読む App" })).toBeTruthy();
    expect(
      screen.getByText("エージェントは、リポジトリに書き込める人と、ここにある App のレビューを読みます"),
    ).toBeTruthy();
    expect(within(await list()).getByText("coderabbitai")).toBeTruthy();
    expect(screen.queryByText(emptyText)).toBeNull();
  });

  it("一覧が空なら「まだありません。ボットのレビューはエージェントに渡りません」", async () => {
    setup(<GithubSection workspaceId={ws} />, githubRoutes().routes);
    expect(await screen.findByText(emptyText)).toBeTruthy();
  });

  it("App の名前を入れて「追加」で POST を呼び、一覧に出て、欄が空になる", async () => {
    const { routes } = githubRoutes();
    const add = spy(routes, "POST", reviewAppsPath);
    setup(<GithubSection workspaceId={ws} />, routes);
    const u = user();
    await u.type(await field(), " coderabbitai ");
    await u.click(addButton());
    expect(within(await list()).getByText("coderabbitai")).toBeTruthy();
    expect(add).toHaveBeenCalledTimes(1);
    expect(add).toHaveBeenCalledWith({ params: { path: { workspaceId: ws } }, body: { slug: "coderabbitai" } });
    await waitFor(async () => expect((await field()).value).toBe(""));
    expect(notice()).toBe("");
  });

  it("空白だけなら「追加」を押せない", async () => {
    setup(<GithubSection workspaceId={ws} />, githubRoutes().routes);
    const input = await field();
    expect(addButton().disabled).toBe(true);
    await user().type(input, "   ");
    expect(addButton().disabled).toBe(true);
  });

  it.each([
    [400, "App を追加できませんでした。名前と、App を組織に入れてあることを確かめてください"],
    [409, "この App はすでに追加されています"],
    // GitHub の側の失敗などは、名前のせいにしない
    [500, "App を追加できませんでした"],
  ])("追加に失敗したら(%i)、入れた名前を残してお知らせを出す", async (status, message) => {
    const { routes } = githubRoutes();
    routes.POST = {
      ...routes.POST,
      [reviewAppsPath]: () => Promise.reject(new ApiError(status, "error", "server message")),
    };
    setup(<GithubSection workspaceId={ws} />, routes);
    const u = user();
    const input = await field();
    await u.type(input, "coderabbitai");
    await u.click(addButton());
    await waitFor(() => expect(notice()).toBe(message));
    expect(input.value).toBe("coderabbitai");
  });

  it("「外す」で DELETE を呼び、一覧から消える", async () => {
    const { routes } = githubRoutes({ reviewApps: sampleReviewApps });
    const remove = spy(routes, "DELETE", reviewAppPath);
    setup(<GithubSection workspaceId={ws} />, routes);
    await user().click(await screen.findByRole("button", { name: "coderabbitai を外す" }));
    await waitFor(() => expect(screen.queryByText("coderabbitai")).toBeNull());
    expect(remove).toHaveBeenCalledTimes(1);
    expect(remove).toHaveBeenCalledWith({
      params: { path: { workspaceId: ws, userId: sampleReviewApps[0].userId } },
    });
    // ほかの App は残る
    expect(within(await list()).getAllByRole("listitem")).toHaveLength(sampleReviewApps.length - 1);
  });

  it("ほかで外されていた(404)なら、エラーを出さず、一覧を取り直す", async () => {
    const { routes, state } = githubRoutes({ reviewApps: sampleReviewApps });
    routes.DELETE = {
      ...routes.DELETE,
      [reviewAppPath]: () => {
        state.reviewApps = [];
        throw new ApiError(404, "not_found", "not found");
      },
    };
    setup(<GithubSection workspaceId={ws} />, routes);
    await user().click(await screen.findByRole("button", { name: "coderabbitai を外す" }));
    expect(await screen.findByText(emptyText)).toBeTruthy();
    expect(notice()).toBe("");
  });

  it("管理者でなければ、一覧だけを出して「追加」と「外す」を出さない", async () => {
    setup(
      <GithubSection workspaceId={ws} />,
      githubRoutes({ reviewApps: sampleReviewApps, canManage: false }).routes,
    );
    expect(within(await list()).getByText("coderabbitai")).toBeTruthy();
    expect(screen.queryByRole("textbox", { name: "App の名前" })).toBeNull();
    expect(screen.queryByRole("button", { name: "追加" })).toBeNull();
    expect(screen.queryByRole("button", { name: /を外す$/ })).toBeNull();
  });

  it("relaydesk の App が無ければ、この節を出さない", async () => {
    setup(<GithubSection workspaceId={ws} />, githubRoutes({ app: null, reviewApps: sampleReviewApps }).routes);
    expect(await screen.findByRole("button", { name: "GitHub で作成" })).toBeTruthy();
    expect(screen.queryByRole("heading", { name: "レビューを読む App" })).toBeNull();
    expect(screen.queryByText("coderabbitai")).toBeNull();
  });
});
