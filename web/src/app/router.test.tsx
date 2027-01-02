import { QueryClient } from "@tanstack/react-query";
import { RouterProvider, createMemoryHistory } from "@tanstack/react-router";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api/client";
import type { components } from "../api/schema.gen";
import { fakeApi, type FakeRoutes } from "../testing/fakeApi";
import { AppProviders } from "./AppProviders";
import type { Auth } from "./auth";
import { clearNotice } from "./notice";
import { defaultViewState, viewSearch, type ViewState } from "../features/tasks/view";
import { createAppRouter } from "./router";
import type { ConnectWorkspaceEvents, WorkspaceEventHandlers } from "./workspaceEvents";

type Me = components["schemas"]["Me"];
type Workspace = components["schemas"]["Workspace"];

const me: Me = { id: "u1", displayName: "佐藤 花子", emailVerified: true, systemAdmin: false };
const admin: Me = { ...me, systemAdmin: true };
const ws1: Workspace = { id: "w1", name: "開発チーム", description: "" };
const ws2: Workspace = { id: "w2", name: "運用チーム", description: "" };
const p1: components["schemas"]["Project"] = {
  id: "p1",
  key: "WEB",
  name: "Web 画面の刷新",
  description: "",
  archived: false,
  status: "in_progress",
  visibility: "public",
  ownerId: me.id,
  participants: [],
  myRole: "owner",
};

const t1: components["schemas"]["Task"] = {
  id: "t1",
  key: "WEB-1",
  projectId: p1.id,
  title: "ログイン画面を作る",
  body: "",
  statusId: "s1",
  labelIds: [],
  assignees: [],
  properties: [],
  pullRequests: { open: 0, draft: 0, merged: 0, closed: 0 },
  createdBy: { kind: "user", id: me.id },
  createdAt: "2026-12-01T09:00:00Z",
  updatedAt: "2026-12-01T09:00:00Z",
};

function fakeAuth(token: string | null = "t"): Auth {
  return {
    signIn: vi.fn().mockResolvedValue(undefined),
    handleCallback: vi.fn().mockResolvedValue(undefined),
    getToken: vi.fn().mockResolvedValue(token),
    signOut: vi.fn().mockResolvedValue(undefined),
    removeUser: vi.fn().mockResolvedValue(undefined),
  };
}

type Params = { params: { path: Record<string, string> } };

// サーバの代わり。workspaces は可変で、招待の承認・作成で増える。
function server(opts: { me?: Me; workspaces?: Workspace[]; invitations?: unknown[] } = {}) {
  const state = { workspaces: [...(opts.workspaces ?? [ws1])] };
  const postSession = vi.fn(() => ({ data: opts.me ?? me }));
  const routes: FakeRoutes = {
    POST: {
      "/api/session": postSession,
      "/api/workspaces": (init) => {
        const body = (init as { body: { name: string } }).body;
        const created = { id: "w-new", name: body.name, description: "" };
        state.workspaces.push(created);
        return { data: created };
      },
      "/api/me/invitations/{invitationId}/accept": () => {
        state.workspaces.push(ws2);
        return { data: ws2 };
      },
    },
    GET: {
      "/api/workspaces": () => ({ data: [...state.workspaces] }),
      "/api/workspaces/{workspaceId}": (init) => {
        const id = (init as Params).params.path.workspaceId;
        const found = state.workspaces.find((w) => w.id === id);
        if (found === undefined) throw new ApiError(404, "not_found", "not found");
        return { data: found };
      },
      "/api/me/invitations": () => ({ data: opts.invitations ?? [] }),
      "/api/me/oauth-connections": () => ({ data: [] }),
      "/api/oauth/requests/{requestId}": () => ({
        data: { id: "r1", clientName: "Claude Code", redirectHost: "localhost:53682", destination: "local" },
      }),
      // シェル(サイドメニュー)が取るもの
      "/api/workspaces/{workspaceId}/members": () => ({ data: [] }),
      "/api/workspaces/{workspaceId}/service-accounts": () => ({ data: [] }),
      "/api/workspaces/{workspaceId}/projects": () => ({ data: [p1] }),
      "/api/workspaces/{workspaceId}/teams": () => ({ data: [] }),
      "/api/workspaces/{workspaceId}/agents": () => ({ data: { enabled: true, canManage: false, agents: [] } }),
      "/api/workspaces/{workspaceId}/notifications/unread-count": () => ({ data: { count: 0 } }),
      // 受信箱が取るもの
      "/api/workspaces/{workspaceId}/notifications": () => ({ data: [] }),
      // マイタスクが取るもの(他に statuses・labels)
      "/api/workspaces/{workspaceId}/my-tasks": () => ({ data: [] }),
      // プロジェクトの画面の枠が取るもの
      "/api/workspaces/{workspaceId}/projects/{projectId}": (init) => {
        if ((init as Params).params.path.projectId !== p1.id) throw new ApiError(404, "not_found", "not found");
        return { data: p1 };
      },
      // プロジェクトのタスクのタブが取るもの(マイルストーンのタブも milestones を取る)
      "/api/workspaces/{workspaceId}/projects/{projectId}/tasks": () => ({ data: [] }),
      "/api/workspaces/{workspaceId}/statuses": () => ({ data: [] }),
      "/api/workspaces/{workspaceId}/labels": () => ({ data: [] }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/milestones": () => ({ data: [] }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/properties": () => ({ data: [] }),
      "/api/system/admins": () => ({ data: [{ id: admin.id, displayName: admin.displayName, disabled: false }] }),
      // タスクの詳細が取るもの。WEB-OLD は移す前のキーで、移した先の WEB-1 を返す
      "/api/workspaces/{workspaceId}/tasks/by-key/{key}": (init) => {
        const key = (init as Params).params.path.key;
        if (key !== t1.key && key !== "WEB-OLD") throw new ApiError(404, "not_found", "not found");
        return { data: t1 };
      },
      "/api/workspaces/{workspaceId}/tasks/{taskId}": () => ({ data: t1 }),
      "/api/workspaces/{workspaceId}/tasks/{taskId}/activities": () => ({ data: [] }),
      "/api/workspaces/{workspaceId}/tasks/{taskId}/relations": () => ({ data: [] }),
      "/api/workspaces/{workspaceId}/tasks/{taskId}/comments": () => ({ data: [] }),
      "/api/workspaces/{workspaceId}/tasks/{taskId}/attachments": () => ({ data: [] }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/mention-candidates": () => ({ data: { members: [], teams: [] } }),
      "/api/workspaces/{workspaceId}/tasks/{taskId}/subscription": () => ({ data: { subscribed: false } }),
    },
  };
  return { routes, postSession, state };
}

function setup(
  path: string,
  routes: FakeRoutes,
  auth: Auth = fakeAuth(),
  events?: ConnectWorkspaceEvents,
) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const router = createAppRouter(createMemoryHistory({ initialEntries: [path] }));
  render(
    <AppProviders
      api={fakeApi(routes)}
      auth={auth}
      events={events}
      mcpUrl="https://mcp.relaydesk.example/mcp"
      queryClient={queryClient}
    >
      <RouterProvider router={router} />
    </AppProviders>,
  );
  const pathname = () => router.state.location.pathname;
  return { router, queryClient, pathname };
}

beforeEach(() => {
  localStorage.clear();
  sessionStorage.clear();
});
afterEach(() => {
  cleanup();
  clearNotice();
});

describe("無効のアカウント", () => {
  it("/disabled は無効の案内を出し、サインアウトで /welcome へ移る", async () => {
    const { routes, postSession } = server();
    const auth = fakeAuth();
    const { pathname } = setup("/disabled", routes, auth);
    expect(await screen.findByText("このアカウントは無効です。管理者に連絡してください")).toBeTruthy();
    // セッションは確立しない(無効の利用者は 403 になる)
    expect(postSession).not.toHaveBeenCalled();
    await userEvent.click(screen.getByRole("button", { name: "サインアウト" }));
    await waitFor(() => expect(pathname()).toBe("/welcome"));
    expect(auth.signOut).toHaveBeenCalledTimes(1);
  });
});

describe("セッション", () => {
  it("サインインしていなければ /welcome へ移る", async () => {
    const { routes, postSession } = server();
    const { pathname } = setup("/", routes, fakeAuth(null));
    expect(await screen.findByRole("button", { name: "サインイン" })).toBeTruthy();
    expect(pathname()).toBe("/welcome");
    expect(postSession).not.toHaveBeenCalled();
  });

  it("セッションを確立できなければエラーを出し、再試行できる", async () => {
    const { routes } = server();
    let fail = true;
    const ok = routes.POST!["/api/session"];
    routes.POST!["/api/session"] = (init) => {
      if (fail) throw new ApiError(503, "internal", "unavailable");
      return ok(init);
    };
    const { pathname } = setup("/", routes);
    expect(await screen.findByText("サーバーに接続できませんでした")).toBeTruthy();
    fail = false;
    await userEvent.click(screen.getByRole("button", { name: "再試行" }));
    await waitFor(() => expect(pathname()).toBe("/w/w1/inbox"));
  });

  it("起動で postSession を 1 回だけ呼ぶ", async () => {
    const { routes, postSession } = server();
    const { router, pathname } = setup("/", routes);
    await waitFor(() => expect(pathname()).toBe("/w/w1/inbox"));
    await router.navigate({ to: "/invitations" });
    expect(await screen.findByRole("heading", { name: "招待" })).toBeTruthy();
    expect(postSession).toHaveBeenCalledTimes(1);
  });
});

describe("/ の行き先", () => {
  it("ワークスペースの一覧の先頭へ移る", async () => {
    const { routes } = server({ workspaces: [ws1, ws2] });
    const { pathname } = setup("/", routes);
    await waitFor(() => expect(pathname()).toMatch(/^\/w\/w1(\/|$)/));
    expect(await screen.findByRole("heading", { name: "Inbox" })).toBeTruthy();
  });

  it("最後に開いたワークスペースが一覧にあればそこへ移る", async () => {
    localStorage.setItem("relaydesk.lastWorkspaceId", "w2");
    const { routes } = server({ workspaces: [ws1, ws2] });
    const { pathname } = setup("/", routes);
    await waitFor(() => expect(pathname()).toMatch(/^\/w\/w2(\/|$)/));
    expect(await screen.findByRole("heading", { name: "Inbox" })).toBeTruthy();
  });

  it("最後に開いたワークスペースが一覧に無ければ先頭へ移る", async () => {
    localStorage.setItem("relaydesk.lastWorkspaceId", "w-gone");
    const { routes } = server({ workspaces: [ws1, ws2] });
    const { pathname } = setup("/", routes);
    await waitFor(() => expect(pathname()).toMatch(/^\/w\/w1(\/|$)/));
    expect(await screen.findByRole("heading", { name: "Inbox" })).toBeTruthy();
  });

  it("開いたワークスペースを覚える", async () => {
    const { routes } = server({ workspaces: [ws1, ws2] });
    setup("/w/w2/my-tasks", routes);
    expect(await screen.findByRole("heading", { name: "マイタスク" })).toBeTruthy();
    expect(localStorage.getItem("relaydesk.lastWorkspaceId")).toBe("w2");
  });

  it("所属が 0 なら /invitations へ移る", async () => {
    const { routes } = server({ workspaces: [] });
    const { pathname } = setup("/", routes);
    expect(await screen.findByRole("heading", { name: "招待" })).toBeTruthy();
    expect(pathname()).toBe("/invitations");
    expect(screen.queryByRole("button", { name: "ワークスペースを作る" })).toBeNull();
    expect(screen.queryByRole("link", { name: "システム管理" })).toBeNull();
  });
});

describe("MCP の承認と接続中のアプリ", () => {
  it("未ログインで承認画面を開くと、サインインの後に同じ URL(クエリ込み)へ戻る", async () => {
    const { routes } = server();
    const first = setup("/oauth/consent?request=r1", routes, fakeAuth(null));
    expect(await screen.findByRole("button", { name: "サインイン" })).toBeTruthy();
    expect(first.pathname()).toBe("/welcome");
    cleanup();
    // IdP から戻ったところ(サインイン済み)
    const second = setup("/auth/callback", routes);
    await waitFor(() => expect(second.pathname()).toBe("/oauth/consent"));
    expect(second.router.state.location.searchStr).toBe("?request=r1");
    expect(await screen.findByRole("button", { name: "許可する" })).toBeTruthy();
  });

  it("戻り先が外のサイト(//host)なら使わず / へ移る", async () => {
    sessionStorage.setItem("relaydesk:returnTo", "//evil.example/x");
    const { routes } = server();
    const { pathname } = setup("/auth/callback", routes);
    await waitFor(() => expect(pathname()).toMatch(/^\/w\/w1(\/|$)/));
  });

  it("アカウントのメニューから接続中のアプリへ行ける", async () => {
    const { routes } = server();
    const { pathname } = setup("/w/w1/inbox", routes);
    const nav = within(await screen.findByRole("navigation", { name: "メインメニュー" }));
    await userEvent.click(await nav.findByRole("button", { name: "アカウントのメニュー" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "接続中のアプリ" }));
    await waitFor(() => expect(pathname()).toBe("/connections"));
    expect(await screen.findByText("接続中のアプリはありません")).toBeTruthy();
  });
});

describe("招待", () => {
  it("所属が 0 のシステム管理者はワークスペースを作れ、作るとそのワークスペースへ移る", async () => {
    const { routes } = server({ me: admin, workspaces: [] });
    const { pathname } = setup("/", routes);
    const create = await screen.findByRole("button", { name: "ワークスペースを作る" });
    expect(screen.getByRole("link", { name: "システム管理" })).toBeTruthy();
    await userEvent.click(create);
    await userEvent.type(screen.getByLabelText("名前"), "新しいチーム");
    await userEvent.click(screen.getByRole("button", { name: "作る" }));
    await waitFor(() => expect(pathname()).toMatch(/^\/w\/w-new(\/|$)/));
    expect(await screen.findByRole("heading", { name: "Inbox" })).toBeTruthy();
  });

  it("招待を承認すると一覧を取り直してそのワークスペースへ移る", async () => {
    const invitation = {
      id: "i1",
      workspaceId: "w2",
      workspaceName: "運用チーム",
      expiresAt: "2099-01-01T00:00:00Z",
    };
    const { routes } = server({ workspaces: [], invitations: [invitation] });
    // 所属 0 で / から招待へ来る(一覧 [] がキャッシュに残る)
    const { pathname, queryClient } = setup("/", routes);
    expect(await screen.findByText("運用チーム")).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "参加する" }));
    await waitFor(() => expect(pathname()).toMatch(/^\/w\/w2(\/|$)/));
    expect(await screen.findByRole("heading", { name: "Inbox" })).toBeTruthy();
    expect(queryClient.getQueryData(["workspaces"])).toEqual([ws2]);
  });

  it("所属があってもアカウントのメニューから招待へ行け(件数を出す)、ワークスペースへ戻れる", async () => {
    const invitation = { id: "i1", workspaceId: "w2", workspaceName: "運用チーム", expiresAt: "2099-01-01T00:00:00Z" };
    const { routes } = server({ workspaces: [ws1], invitations: [invitation] });
    const { pathname } = setup("/w/w1/inbox", routes);
    const nav = within(await screen.findByRole("navigation", { name: "メインメニュー" }));
    await userEvent.click(await nav.findByRole("button", { name: "アカウントのメニュー(未応答の招待 1 件)" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "招待(1 件)" }));
    await waitFor(() => expect(pathname()).toBe("/invitations"));
    expect(await screen.findByText("運用チーム")).toBeTruthy();
    await userEvent.click(screen.getByRole("link", { name: "ワークスペースへ戻る" }));
    await waitFor(() => expect(pathname()).toMatch(/^\/w\/w1(\/|$)/));
  });

  it("未応答の招待があるとサイドメニューの自分のアバターに印を付け、無ければ付けない", async () => {
    const invitation = { id: "i1", workspaceId: "w2", workspaceName: "運用チーム", expiresAt: "2099-01-01T00:00:00Z" };
    const { routes } = server({ workspaces: [ws1], invitations: [invitation] });
    setup("/w/w1/inbox", routes);
    const nav = await screen.findByRole("navigation", { name: "メインメニュー" });
    await within(nav).findByRole("button", { name: "アカウントのメニュー(未応答の招待 1 件)" });
    const dot = nav.querySelector("[data-invitation-dot]");
    expect(dot?.parentElement?.querySelector("[title]")?.getAttribute("title")).toBe(me.displayName);
    cleanup();

    setup("/w/w1/inbox", server({ workspaces: [ws1] }).routes);
    const nav2 = await screen.findByRole("navigation", { name: "メインメニュー" });
    await within(nav2).findByRole("button", { name: "アカウントのメニュー" });
    expect(nav2.querySelector("[data-invitation-dot]")).toBeNull();
  });

  it("所属が 0 の招待の画面には、ワークスペースへ戻るリンクを出さない", async () => {
    const { routes } = server({ workspaces: [] });
    setup("/", routes);
    expect(await screen.findByRole("heading", { name: "招待" })).toBeTruthy();
    expect(screen.queryByRole("link", { name: "ワークスペースへ戻る" })).toBeNull();
  });

  it("招待の期限は他の画面と同じく分までで出す(秒を出さない)", async () => {
    const invitation = { id: "i1", workspaceId: "w2", workspaceName: "運用チーム", expiresAt: "2099-01-01T03:04:05Z" };
    const { routes } = server({ workspaces: [], invitations: [invitation] });
    setup("/", routes);
    // 時刻はローカル時刻なので形だけを確かめる
    expect(await screen.findByText(/^期限 \d{4}\/\d{2}\/\d{2} \d{2}:\d{2}$/)).toBeTruthy();
  });
});

describe("ワークスペースの経路", () => {
  it("ワークスペースを切り替えたら、シェルで開いていたダイアログを持ち越さない", async () => {
    const { routes } = server({ workspaces: [ws1, ws2] });
    const { router, pathname, queryClient } = setup("/w/w1/inbox", routes);
    expect(await screen.findByRole("heading", { name: "Inbox" })).toBeTruthy();
    // 前に開いたことがある(読み込みを挟まずにシェルが描き続ける)
    queryClient.setQueryData(["workspace", "w2"], ws2);
    await userEvent.keyboard("?");
    expect(await screen.findByRole("dialog", { name: "キーボードショートカット" })).toBeTruthy();
    await act(() => router.navigate({ to: "/w/$workspaceId/inbox", params: { workspaceId: "w2" } }));
    await waitFor(() => expect(pathname()).toBe("/w/w2/inbox"));
    expect(screen.queryByRole("dialog", { name: "キーボードショートカット" })).toBeNull();
    expect(await screen.findByRole("heading", { name: "Inbox" })).toBeTruthy();
  });


  it("存在しないワークスペース(404)は / へ戻る", async () => {
    const { routes } = server({ workspaces: [ws1] });
    const { pathname } = setup("/w/w-unknown/inbox", routes);
    await waitFor(() => expect(pathname()).toMatch(/^\/w\/w1(\/|$)/));
    expect(await screen.findByRole("heading", { name: "Inbox" })).toBeTruthy();
  });

  it.each([
    ["/w/w1/inbox", "Inbox"],
    ["/w/w1/my-tasks", "マイタスク"],
    ["/w/w1/projects", "プロジェクト"],
    ["/w/w1/projects/archived", "アーカイブ済みのプロジェクト"],
    ["/w/w1/settings/members", "ワークスペース設定"],
    ["/w/w1/projects/p1/tasks", p1.name],
    ["/w/w1/tasks/WEB-1", t1.title],
  ])("%s の画面を出す", async (path, heading) => {
    const { routes } = server();
    setup(path, routes);
    expect(await screen.findByRole("heading", { name: heading })).toBeTruthy();
  });
});

describe("旧 URL", () => {
  it.each([
    ["/w/w1/teams", "/w/w1/settings/teams"],
    ["/w/w1/agents", "/w/w1/settings/agents"],
  ])("%s は設定の同じ節(%s)に置き換える", async (from, to) => {
    const { routes } = server();
    const { pathname } = setup(from, routes);
    await waitFor(() => expect(pathname()).toBe(to));
    expect(await screen.findByRole("heading", { level: 1, name: "ワークスペース設定" })).toBeTruthy();
  });
});

describe("タスクの詳細", () => {
  it("移す前のキーで開くと、URL を新しいキーに置き換える(履歴を増やさない)", async () => {
    const { routes } = server();
    const { router } = setup("/w/w1/tasks/WEB-OLD", routes);
    expect(await screen.findByRole("heading", { level: 1, name: t1.title })).toBeTruthy();
    await waitFor(() => expect(router.state.location.pathname).toBe("/w/w1/tasks/WEB-1"));
    expect(router.history.length).toBe(1);
  });
});

describe("タスクの表示の状態(search)", () => {
  it("URL に書いた表示の状態を、読み直して同じ状態に戻す", async () => {
    const { routes } = server();
    const { router } = setup("/w/w1/projects/p1/tasks", routes);
    expect(await screen.findByRole("heading", { name: p1.name })).toBeTruthy();
    const state: ViewState = {
      ...defaultViewState,
      view: "board",
      filter: { statusIds: ["s1"], milestoneIds: ["none"], properties: { p1: [true] } },
      board: "prop-1",
    };
    await act(() =>
      router.navigate({
        to: "/w/$workspaceId/projects/$projectId/$tab",
        params: { workspaceId: "w1", projectId: "p1", tab: "tasks" },
        search: viewSearch(state),
      }),
    );
    // 履歴の URL(文字列)から読み直す。既定の値は URL に書かない
    const href = router.state.location.href;
    expect(href).toContain("filter=");
    expect(href).not.toMatch(/group=|sort=|scale=/);
    const reread = createAppRouter(createMemoryHistory({ initialEntries: [href] }));
    await act(() => reread.load());
    expect(reread.state.matches.at(-1)?.search).toEqual(state);
  });

  it("search を付けずに開くと、URL に既定の値を書き足さない", async () => {
    const { routes } = server();
    const { router } = setup("/w/w1/projects/p1/overview", routes);
    expect(await screen.findByRole("heading", { name: p1.name })).toBeTruthy();
    expect(router.state.location.href).toBe("/w/w1/projects/p1/overview");
    await act(() =>
      router.navigate({
        to: "/w/$workspaceId/projects/$projectId/$tab",
        params: { workspaceId: "w1", projectId: "p1", tab: "tasks" },
        search: viewSearch(defaultViewState),
      }),
    );
    expect(router.state.location.href).toBe("/w/w1/projects/p1/tasks");
  });

  it("不正な値は捨てて既定に戻す", async () => {
    const { routes } = server();
    const { router } = setup("/w/w1/projects/p1/tasks?view=x&scale=year&filter=%7Bbad", routes);
    expect(await screen.findByRole("heading", { name: p1.name })).toBeTruthy();
    // 経路の validateSearch が既定に戻した値を画面に渡す
    expect(router.state.matches.at(-1)?.search).toEqual(defaultViewState);
    expect(router.state.location.href).toBe("/w/w1/projects/p1/tasks");
  });

  it("ツールバーで変えた表示を URL の search に書く", async () => {
    const { routes } = server();
    const { router } = setup("/w/w1/projects/p1/tasks", routes);
    await userEvent.click(await screen.findByRole("radio", { name: "ボード" }));
    await waitFor(() => expect(router.state.location.href).toBe("/w/w1/projects/p1/tasks?view=board"));
  });
});

describe("ワークスペースの設定", () => {
  it("知らない節は既定の節(一般)に置き換える", async () => {
    const { routes } = server();
    const { pathname } = setup("/w/w1/settings/unknown", routes);
    await waitFor(() => expect(pathname()).toBe("/w/w1/settings/general"));
    const nav = await screen.findByRole("navigation", { name: "設定の項目" });
    expect(within(nav).getByRole("link", { name: "一般" }).getAttribute("aria-current")).toBe("page");
  });

  it.each([
    ["チーム", "/w/w1/settings/teams"],
    ["エージェント", "/w/w1/settings/agents"],
    ["使用量", "/w/w1/settings/usage"],
  ])("サブメニューの「%s」は設定の枠の中に出し、サブメニューが残って選んだ項目になる", async (name, path) => {
    const { routes } = server();
    const { pathname } = setup("/w/w1/settings/general", routes);
    const nav = await screen.findByRole("navigation", { name: "設定の項目" });
    await userEvent.click(within(nav).getByRole("link", { name }));
    await waitFor(() => expect(pathname()).toBe(path));
    expect(await screen.findByRole("heading", { level: 2, name })).toBeTruthy();
    expect(screen.getByRole("heading", { level: 1, name: "ワークスペース設定" })).toBeTruthy();
    const after = screen.getByRole("navigation", { name: "設定の項目" });
    expect(within(after).getByRole("link", { name }).getAttribute("aria-current")).toBe("page");
  });
});

describe("GitHub App の戻り", () => {
  it("/github/app-created は code・state で変換し、設定の GitHub 連携に置き換える(履歴を増やさない)", async () => {
    const { routes } = server();
    const convert = vi.fn(() => ({ data: { workspaceId: ws1.id } }));
    routes.POST = { ...routes.POST, "/api/github/app-manifests/conversions": convert };
    routes.GET = {
      ...routes.GET,
      "/api/workspaces/{workspaceId}/github": () => ({ data: { enabled: true, canManage: true, installations: [] } }),
    };
    const { router, pathname } = setup("/github/app-created?code=123&state=abc", routes);
    await waitFor(() => expect(pathname()).toBe("/w/w1/settings/github"));
    expect(router.history.length).toBe(1);
    expect(convert).toHaveBeenCalledWith({ body: { code: "123", state: "abc" } });
  });
});

describe("プロジェクトのタブ", () => {
  it("知らないタブは既定のタブ(タスク)に置き換える", async () => {
    const { routes } = server();
    const { pathname } = setup("/w/w1/projects/p1/unknown", routes);
    await waitFor(() => expect(pathname()).toBe("/w/w1/projects/p1/tasks"));
    const tabs = await screen.findByRole("navigation", { name: "プロジェクトの画面" });
    expect(within(tabs).getByRole("link", { name: "タスク" }).getAttribute("aria-current")).toBe("page");
  });

  it("タブを選ぶとそのタブへ移る", async () => {
    const { routes } = server();
    const { pathname } = setup("/w/w1/projects/p1/tasks", routes);
    const tabs = await screen.findByRole("navigation", { name: "プロジェクトの画面" });
    await userEvent.click(within(tabs).getByRole("link", { name: "マイルストーン" }));
    await waitFor(() => expect(pathname()).toBe("/w/w1/projects/p1/milestones"));
  });
});

describe("システム管理", () => {
  it("systemAdmin: false は /admin を開けない", async () => {
    const { routes } = server({ me });
    const { pathname } = setup("/admin", routes);
    await waitFor(() => expect(pathname()).toMatch(/^\/w\/w1(\/|$)/));
    expect(await screen.findByRole("heading", { name: "Inbox" })).toBeTruthy();
    expect(screen.queryByRole("heading", { name: "システム管理" })).toBeNull();
  });

  it("システム管理者は /admin を開ける", async () => {
    const { routes } = server({ me: admin });
    setup("/admin", routes);
    expect(await screen.findByRole("heading", { name: "システム管理" })).toBeTruthy();
    expect(await screen.findByText("佐藤 花子")).toBeTruthy();
  });

  it("追加が 403 なら権限が無いことを通知し、セッションを取り直して / へ移る", async () => {
    const { routes, postSession } = server({ me: admin });
    routes.POST!["/api/system/admins"] = () => {
      throw new ApiError(403, "forbidden", "forbidden");
    };
    const { pathname } = setup("/admin", routes);
    await userEvent.type(await screen.findByLabelText("追加するメールアドレス"), "a@example.com");
    // サーバではもうシステム管理者でない
    postSession.mockReturnValue({ data: me });
    await userEvent.click(screen.getByRole("button", { name: "追加" }));
    expect(
      await screen.findByText(
        "システム管理者ではなくなったため、この操作はできません。必要なら他のシステム管理者に頼んでください",
      ),
    ).toBeTruthy();
    await waitFor(() => expect(pathname()).toMatch(/^\/w\/w1(\/|$)/));
    expect(await screen.findByRole("heading", { name: "Inbox" })).toBeTruthy();
  });

  it("自分を外すとセッションを取り直し、システム管理者でなくなったので / へ移る", async () => {
    const { routes, postSession } = server({ me: admin });
    const remove = vi.fn(() => ({}));
    routes.DELETE = { "/api/system/admins/{userId}": remove };
    const { pathname } = setup("/admin", routes);
    const button = await screen.findByRole("button", { name: "佐藤 花子 をシステム管理者から外す" });
    postSession.mockReturnValue({ data: me });
    await userEvent.click(button);
    await waitFor(() => expect(pathname()).toMatch(/^\/w\/w1(\/|$)/));
    expect(await screen.findByRole("heading", { name: "Inbox" })).toBeTruthy();
    expect(remove).toHaveBeenCalledWith({ params: { path: { userId: admin.id } } });
    expect(postSession).toHaveBeenCalledTimes(2);
  });
});

describe("ワークスペースのイベント", () => {
  function eventsSpy() {
    const connections: { workspaceId: string; handlers: WorkspaceEventHandlers; close: () => void }[] =
      [];
    const events: ConnectWorkspaceEvents = (workspaceId, handlers) => {
      const close = vi.fn();
      connections.push({ workspaceId, handlers, close });
      return close;
    };
    return { events, connections };
  }

  it("同じワークスペースの中で画面を移っても接続し直さない", async () => {
    const { routes } = server();
    const { events, connections } = eventsSpy();
    const { router } = setup("/w/w1/inbox", routes, fakeAuth(), events);
    expect(await screen.findByRole("heading", { name: "Inbox" })).toBeTruthy();
    await router.navigate({ to: "/w/$workspaceId/my-tasks", params: { workspaceId: "w1" } });
    expect(await screen.findByRole("heading", { name: "マイタスク" })).toBeTruthy();
    expect(connections.map((c) => c.workspaceId)).toEqual(["w1"]);
    expect(connections[0].close).not.toHaveBeenCalled();
  });

  it("所属を確かめられないワークスペースと招待の画面では接続しない", async () => {
    const { routes } = server({ workspaces: [] });
    const { events, connections } = eventsSpy();
    const { pathname } = setup("/w/w-unknown/inbox", routes, fakeAuth(), events);
    expect(await screen.findByRole("heading", { name: "招待" })).toBeTruthy();
    expect(pathname()).toBe("/invitations");
    expect(connections).toEqual([]);
  });

  it("外されたら通知を出し、外されたワークスペースへ戻らずに一覧の別のワークスペースへ移る", async () => {
    const { routes, state } = server({ workspaces: [ws1, ws2] });
    const { events, connections } = eventsSpy();
    // / から入り、一覧 [w1, w2] をキャッシュに持った状態にする
    const { pathname } = setup("/", routes, fakeAuth(), events);
    expect(await screen.findByRole("heading", { name: "Inbox" })).toBeTruthy();
    expect(localStorage.getItem("relaydesk.lastWorkspaceId")).toBe("w1");

    state.workspaces = [ws2];
    act(() => connections[0].handlers.onEvent({ type: "membership.revoked" }));

    await waitFor(() => expect(pathname()).toMatch(/^\/w\/w2(\/|$)/));
    expect(await screen.findByText("このワークスペースのメンバーではなくなりました")).toBeTruthy();
    expect(await screen.findByRole("heading", { name: "Inbox" })).toBeTruthy();
    expect(connections.map((c) => c.workspaceId)).toEqual(["w1", "w2"]);
  });
});
