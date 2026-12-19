import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { clearNotice, useNotice } from "../../app/notice";
import { fakeApi, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { githubRoutes, sampleApp, sampleReviewerApp } from "../../testing/githubRoutes";
import { sampleWorkspace } from "../../testing/samples";
import { agentRoutes } from "../../testing/agentRoutes";
import { GithubSection } from "./GithubSection";
import { useAgentReviewSettings } from "./useSettings";

// 出す・出さないと、消した後の描き直しは連携の取り直しで決まるので、GithubSection ごと描いて確かめる

const ws = sampleWorkspace.id;
const manifestPath = "/api/workspaces/{workspaceId}/github/reviewer-app-manifest";
const reviewerAppPath = "/api/workspaces/{workspaceId}/github/reviewer-app";
const reviewerKeyPath = "/api/workspaces/{workspaceId}/github/reviewer-app/private-key";
const reviewSettingsPath = "/api/workspaces/{workspaceId}/agent-review-settings";
const pem = "-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----\n";
const pemFile = () => new File([pem], "reviewer.private-key.pem");
const title = "レビュー用の App";
const mismatchText =
  "レビュー用の App は、今の App と持ち主が違うため使えません。登録を消して、作り直してください。";
const noImplementerText = `PR を出す App が無いため、今は使えません。同じ持ち主(${sampleReviewerApp.owner})で PR を出す App を登録すると、また使えるようになります。`;
const acme = { id: 1, account: "acme", accountType: "Organization" } as const;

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

// 自動レビューの設定を読んでいる画面の代わり(取り直されたかを、偽の API の呼び出しで確かめる)
function ReviewSettingsReader() {
  useAgentReviewSettings(ws);
  return null;
}

// withReviewSettings: 自動レビューの設定を読む画面も一緒に描く(routes に設定の GET を足しておく)
function setup(routes: FakeRoutes, submitManifest = vi.fn(), withReviewSettings = false) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        <GithubSection workspaceId={ws} submitManifest={submitManifest} />
        {withReviewSettings && <ReviewSettingsReader />}
        <Notice />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  return submitManifest;
}

const section = async () => within(await screen.findByRole("region", { name: title }));
const nameField = async () => (await section()).getByRole<HTMLInputElement>("textbox", { name: "App の名前" });
const createButton = async () =>
  (await section()).getByRole<HTMLButtonElement>("button", { name: "レビュー用の App を作る" });

afterEach(() => {
  cleanup();
  clearNotice();
});

describe("レビュー用の App が無いとき", () => {
  it("管理者には見出し・説明・作成のフォームを出し、作ると、返った url・manifest で submitManifest を呼ぶ", async () => {
    const { routes } = githubRoutes();
    const start = spy(routes, "POST", manifestPath);
    const submit = setup(routes);
    const s = await section();
    expect(s.getByRole("heading", { name: title })).toBeTruthy();
    expect(s.getByText("エージェントのレビューを、PR を出す App と別の名前で書きます")).toBeTruthy();
    expect(s.getByText(`持ち主は ${sampleApp.owner} になります`)).toBeTruthy();
    expect((await nameField()).value).toBe(`${sampleApp.name}-reviewer`);
    await user().click(await createButton());
    await waitFor(() => expect(submit).toHaveBeenCalledTimes(1));
    expect(start).toHaveBeenCalledWith({
      params: { path: { workspaceId: ws } },
      body: { name: `${sampleApp.name}-reviewer` },
    });
    expect(submit).toHaveBeenCalledWith(
      "https://github.com/organizations/your-org/settings/apps/new?state=sample-reviewer-state",
      '{"name":"your-app-reviewer","url":"https://example.com"}',
    );
  });

  it("書き換えた名前を、前後の空白を除いて送る", async () => {
    const { routes } = githubRoutes();
    const start = spy(routes, "POST", manifestPath);
    setup(routes);
    const u = user();
    await u.clear(await nameField());
    await u.type(await nameField(), " my-reviewer ");
    await u.click(await createButton());
    await waitFor(() => expect(start).toHaveBeenCalledTimes(1));
    expect(start.mock.calls[0][0]).toMatchObject({ body: { name: "my-reviewer" } });
  });

  it("実装用の名前が長ければ、既定の名前は -reviewer の前を切って 34 文字にする", async () => {
    setup(githubRoutes({ app: { ...sampleApp, name: "abcdefghijklmnopqrstuvwxyz1234" } }).routes);
    const { value } = await nameField();
    expect(value).toBe("abcdefghijklmnopqrstuvwxy-reviewer");
    expect(value).toHaveLength(34);
    expect((await createButton()).disabled).toBe(false);
  });

  it("35 文字を入れると「34 文字まで」を出して送れない。空でも送れない", async () => {
    const { routes } = githubRoutes();
    const start = spy(routes, "POST", manifestPath);
    setup(routes);
    const u = user();
    await u.clear(await nameField());
    expect((await createButton()).disabled).toBe(true);
    await u.type(await nameField(), "a".repeat(35));
    expect((await section()).getByText("34 文字まで")).toBeTruthy();
    expect((await nameField()).getAttribute("aria-invalid")).toBe("true");
    expect((await createButton()).disabled).toBe(true);
    await u.type(await nameField(), "{Enter}");
    expect(start).not.toHaveBeenCalled();
  });

  it("別のタブで作られていた(409)なら、お知らせを出して、その App を描く", async () => {
    const { routes, state } = githubRoutes();
    routes.POST = {
      [manifestPath]: () => {
        state.reviewerApp = sampleReviewerApp;
        throw new ApiError(409, "conflict", "exists");
      },
    };
    const submit = setup(routes);
    await user().click(await createButton());
    expect(await screen.findByRole("link", { name: sampleReviewerApp.name })).toBeTruthy();
    expect(notice()).toContain("すでにレビュー用の App があります");
    expect(submit).not.toHaveBeenCalled();
  });

  it("reviewerInstallations を返さない古い server でも、作成のフォームを出す", async () => {
    const { routes } = githubRoutes();
    routes.GET = {
      "/api/workspaces/{workspaceId}/github": () => ({
        data: { enabled: true, canManage: true, app: sampleApp, installations: [acme], reviewApps: [] },
      }),
    };
    setup(routes);
    expect(await createButton()).toBeTruthy();
  });

  it("管理者でなければ「レビュー用の App はまだ作られていません」だけを出す", async () => {
    setup(githubRoutes({ canManage: false }).routes);
    const s = await section();
    expect(s.getByText("レビュー用の App はまだ作られていません")).toBeTruthy();
    expect(s.queryByText(/別の名前で書きます/)).toBeNull();
    expect(s.queryByRole("textbox")).toBeNull();
    expect(s.queryByRole("button")).toBeNull();
  });

  it("実装用の App も無ければ、この節を出さない", async () => {
    setup(githubRoutes({ app: null }).routes);
    expect(await screen.findByRole("button", { name: "GitHub で作成" })).toBeTruthy();
    expect(screen.queryByText(/レビュー用の App/)).toBeNull();
  });
});

describe("レビュー用の App があるとき", () => {
  it("名前のリンク・インストール先・「組織に入れる」・「登録を消す」を出す", async () => {
    setup(githubRoutes({ reviewerApp: sampleReviewerApp, reviewerInstallations: [acme] }).routes);
    const s = await section();
    expect(s.getByRole("link", { name: sampleReviewerApp.name }).getAttribute("href")).toBe(sampleReviewerApp.url);
    expect(
      within(s.getByRole("list", { name: "レビュー用の App のインストールの一覧" })).getByText("acme"),
    ).toBeTruthy();
    expect(s.getByRole("link", { name: "組織に入れる" }).getAttribute("href")).toBe(sampleReviewerApp.installUrl);
    expect(s.getByRole("button", { name: "登録を消す" })).toBeTruthy();
    expect(s.queryByRole("textbox")).toBeNull();
  });

  it("管理者でなければ操作を出さない", async () => {
    setup(githubRoutes({ reviewerApp: sampleReviewerApp, canManage: false }).routes);
    const s = await section();
    expect(s.getByRole("link", { name: sampleReviewerApp.name })).toBeTruthy();
    expect(s.queryByRole("link", { name: "組織に入れる" })).toBeNull();
    expect(s.queryByRole("button")).toBeNull();
  });

  it("実装用だけが入っているアカウントには「まだ入っていません」と出す", async () => {
    setup(
      githubRoutes({ reviewerApp: sampleReviewerApp, installations: [acme], reviewerInstallations: [] }).routes,
    );
    expect((await section()).getByText("acme にはまだ入っていません")).toBeTruthy();
  });

  it("両方の App が入っているアカウントには出さない(インストールの ID は App ごとに違う)", async () => {
    setup(
      githubRoutes({
        reviewerApp: sampleReviewerApp,
        installations: [acme],
        reviewerInstallations: [{ ...acme, id: 2 }],
      }).routes,
    );
    const s = await section();
    expect(s.getByText("acme")).toBeTruthy();
    expect(s.queryByText(/まだ入っていません/)).toBeNull();
  });

  it("「登録を消す」は確認の後に DELETE を呼び、作成のフォームに戻って、フォーカスを見出しへ移す", async () => {
    const { routes } = githubRoutes({ reviewerApp: sampleReviewerApp });
    const remove = spy(routes, "DELETE", reviewerAppPath);
    setup(routes);
    await user().click((await section()).getByRole("button", { name: "登録を消す" }));
    const dialog = await screen.findByRole("dialog", { name: "レビュー用の App の登録を消しますか" });
    expect(remove).not.toHaveBeenCalled();
    await user().click(within(dialog).getByRole("button", { name: "登録を消す" }));
    expect(await createButton()).toBeTruthy();
    expect(remove).toHaveBeenCalledTimes(1);
    expect(remove).toHaveBeenCalledWith({ params: { path: { workspaceId: ws } } });
    expect(screen.queryByRole("dialog")).toBeNull();
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("heading", { name: title })));
    // 実装用の App は残る
    expect(screen.getByRole("link", { name: sampleApp.name })).toBeTruthy();
  });

  it("持ち主が実装用と違えば、使えないことを知らせる。「まだ入っていません」は出さない", async () => {
    setup(
      githubRoutes({
        reviewerApp: { ...sampleReviewerApp, owner: "old-org" },
        installations: [acme],
        reviewerInstallations: [{ id: 2, account: "old-org", accountType: "Organization" }],
        reviewerAppOwnerMismatch: true,
      }).routes,
    );
    const s = await section();
    expect(s.getByText(mismatchText)).toBeTruthy();
    expect(s.getByRole("button", { name: "登録を消す" })).toBeTruthy();
    expect(s.queryByText(/まだ入っていません/)).toBeNull();
  });

  it("持ち主が同じなら、使えないことの知らせを出さない", async () => {
    setup(githubRoutes({ reviewerApp: sampleReviewerApp }).routes);
    const s = await section();
    expect(s.queryByText(mismatchText)).toBeNull();
    expect(s.queryByText(noImplementerText)).toBeNull();
  });

  it("ほかで消されていた(404)なら、エラーを出さずに作成のフォームに戻る", async () => {
    const { routes, state } = githubRoutes({ reviewerApp: sampleReviewerApp });
    routes.DELETE = {
      [reviewerAppPath]: () => {
        state.reviewerApp = undefined;
        throw new ApiError(404, "not_found", "not found");
      },
    };
    setup(routes);
    await user().click((await section()).getByRole("button", { name: "登録を消す" }));
    await user().click(within(await screen.findByRole("dialog")).getByRole("button", { name: "登録を消す" }));
    expect(await createButton()).toBeTruthy();
    expect(notice()).toBe("");
  });
});

describe("レビュー用の App だけがあるとき", () => {
  it("実装用の作成のフォームの下に、App と、また使えるようにする方法を出す", async () => {
    setup(githubRoutes({ app: null, reviewerApp: sampleReviewerApp, reviewerInstallations: [acme] }).routes);
    const s = await section();
    expect(screen.getByRole("button", { name: "GitHub で作成" })).toBeTruthy();
    expect(s.getByRole("link", { name: sampleReviewerApp.name })).toBeTruthy();
    expect(s.getByText("acme")).toBeTruthy();
    expect(s.getByText(noImplementerText)).toBeTruthy();
    expect(s.queryByRole("textbox")).toBeNull();
  });

  it("管理者でなければ、説明だけを出して操作を出さない", async () => {
    setup(githubRoutes({ app: null, reviewerApp: sampleReviewerApp, canManage: false }).routes);
    const s = await section();
    expect(s.getByText(noImplementerText)).toBeTruthy();
    expect(s.queryByRole("button")).toBeNull();
  });

  it("実装用の登録を消しても、レビュー用の節が残る", async () => {
    setup(githubRoutes({ reviewerApp: sampleReviewerApp }).routes);
    const implementer = within(await screen.findByRole("region", { name: "GitHub 連携" }));
    await user().click(implementer.getByRole("button", { name: "登録を消す" }));
    await user().click(within(await screen.findByRole("dialog")).getByRole("button", { name: "登録を消す" }));
    expect(await screen.findByRole("button", { name: "GitHub で作成" })).toBeTruthy();
    expect((await section()).getByText(noImplementerText)).toBeTruthy();
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("heading", { name: "GitHub 連携" })));
  });

  it("登録を消すと節が無くなり、フォーカスを「GitHub 連携」の見出しへ移す", async () => {
    const { routes } = githubRoutes({ app: null, reviewerApp: sampleReviewerApp });
    const remove = spy(routes, "DELETE", reviewerAppPath);
    setup(routes);
    await user().click((await section()).getByRole("button", { name: "登録を消す" }));
    await user().click(within(await screen.findByRole("dialog")).getByRole("button", { name: "登録を消す" }));
    await waitFor(() => expect(screen.queryByRole("region", { name: title })).toBeNull());
    expect(remove).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("dialog")).toBeNull();
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("heading", { name: "GitHub 連携" })));
  });
});

describe("既存のレビュー用の App と鍵の入れ替え", () => {
  it("管理者は「既存の App を使う」で App ID と .pem を入れて登録でき、POST を呼んでその App を出す", async () => {
    const { routes } = githubRoutes();
    const register = spy(routes, "POST", reviewerAppPath);
    routes.GET = { ...routes.GET, [reviewSettingsPath]: agentRoutes().routes.GET?.[reviewSettingsPath] as FakeRoute };
    const readReviewSettings = spy(routes, "GET", reviewSettingsPath);
    setup(routes, vi.fn(), true);
    await waitFor(() => expect(readReviewSettings).toHaveBeenCalledTimes(1));
    const u = user();
    await u.click((await section()).getByRole("radio", { name: "既存の App を使う" }));
    const s = await section();
    expect(s.getByText(`PR を出す App と同じ持ち主(${sampleApp.owner})の App を選んでください`)).toBeTruthy();
    expect(s.getByText("要る権限: Pull requests(読み書き)、Contents(読み取り)、Metadata(読み取り)")).toBeTruthy();
    // レビュー用は Webhook を使わない
    expect(s.queryByText(/Webhook/)).toBeNull();
    await u.type(s.getByRole("textbox", { name: "App ID" }), "456");
    await u.upload(s.getByLabelText("秘密鍵"), pemFile());
    await u.click(s.getByRole("button", { name: "登録する" }));
    await waitFor(() => expect(register).toHaveBeenCalledTimes(1));
    expect(register).toHaveBeenCalledWith({
      params: { path: { workspaceId: ws } },
      body: { appId: 456, privateKey: pem },
    });
    expect((await section()).getByRole("link", { name: sampleReviewerApp.name })).toBeTruthy();
    // レビュー役を選べるようになるので、自動レビューの設定も取り直す
    await waitFor(() => expect(readReviewSettings).toHaveBeenCalledTimes(2));
  });

  it("「鍵を入れ替える」で .pem を選ぶと PUT を呼び、古い鍵を消す案内とレビュー用の App の設定へのリンクを出す", async () => {
    const { routes } = githubRoutes({ reviewerApp: sampleReviewerApp });
    const rotate = spy(routes, "PUT", reviewerKeyPath);
    setup(routes);
    const u = user();
    await u.click((await section()).getByRole("button", { name: "鍵を入れ替える" }));
    const dialog = await screen.findByRole("dialog", { name: "秘密鍵を入れ替える" });
    await u.upload(within(dialog).getByLabelText("秘密鍵"), pemFile());
    await u.click(within(dialog).getByRole("button", { name: "入れ替える" }));
    await waitFor(() => expect(rotate).toHaveBeenCalledTimes(1));
    expect(rotate).toHaveBeenCalledWith({ params: { path: { workspaceId: ws } }, body: { privateKey: pem } });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    const s = await section();
    expect(s.getByText("鍵を入れ替えました。GitHub の App の設定で、古い鍵を消してください。")).toBeTruthy();
    expect(s.getByRole("link", { name: "App の設定を開く" }).getAttribute("href")).toBe(
      "https://github.com/organizations/your-org/settings/apps/your-app-reviewer",
    );
    // 実装用の節には出さない
    const implementer = within(screen.getByRole("region", { name: "GitHub 連携" }));
    expect(implementer.queryByText(/鍵を入れ替えました/)).toBeNull();
  });

  it("GitHub で App の名前を変えていたら、案内とリンクは入れ替えた後のスラッグで出す", async () => {
    const { routes, state } = githubRoutes({ reviewerApp: sampleReviewerApp });
    const renamed = { ...sampleReviewerApp, name: "renamed-reviewer", slug: "renamed-reviewer" };
    routes.PUT = {
      ...routes.PUT,
      // サーバは入れ替えのときに、GitHub の今のスラッグを登録に取り込む
      [reviewerKeyPath]: () => {
        state.reviewerApp = renamed;
        return { data: renamed };
      },
    };
    setup(routes);
    const u = user();
    await u.click((await section()).getByRole("button", { name: "鍵を入れ替える" }));
    const dialog = await screen.findByRole("dialog", { name: "秘密鍵を入れ替える" });
    await u.upload(within(dialog).getByLabelText("秘密鍵"), pemFile());
    await u.click(within(dialog).getByRole("button", { name: "入れ替える" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    const s = await section();
    expect(await s.findByText("鍵を入れ替えました。GitHub の App の設定で、古い鍵を消してください。")).toBeTruthy();
    expect(s.getByRole("link", { name: "App の設定を開く" }).getAttribute("href")).toBe(
      "https://github.com/organizations/your-org/settings/apps/renamed-reviewer",
    );
  });
});
