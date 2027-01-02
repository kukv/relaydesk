import { QueryClient } from "@tanstack/react-query";
import { RouterProvider, createMemoryHistory } from "@tanstack/react-router";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api/client";
import type { components } from "../api/schema.gen";
import { fakeApi, type FakeRoutes } from "../testing/fakeApi";
import { mockMatchMedia } from "../testing/matchMedia";
import { AppProviders } from "./AppProviders";
import type { Auth } from "./auth";
import { clearNotice } from "./notice";
import { createAppRouter } from "./router";

type Schemas = components["schemas"];

const me: Schemas["Me"] = { id: "u1", displayName: "佐藤 花子", emailVerified: true, systemAdmin: false };
const ws1: Schemas["Workspace"] = { id: "w1", name: "開発チーム", description: "" };
const ws2: Schemas["Workspace"] = { id: "w2", name: "運用チーム", description: "" };
const ws3: Schemas["Workspace"] = { id: "w3", name: "営業", description: "" };

function member(id: string, role: Schemas["WorkspaceRole"], kind: "user" | "agent" = "user"): Schemas["Member"] {
  return { principal: { kind, id }, displayName: id, role, serviceAccount: false, automation: false };
}

function project(id: string, name: string, visibility: Schemas["ProjectVisibility"]): Schemas["Project"] {
  return {
    id,
    key: id.toUpperCase(),
    name,
    description: "",
    archived: false,
    status: "in_progress",
    visibility,
    ownerId: "u1",
    participants: [],
    myRole: "owner",
  };
}

type Path = { params: { path: { workspaceId: string } } };
const wsOf = (init: unknown) => (init as Path).params.path.workspaceId;

function fakeAuth(): Auth {
  return {
    signIn: vi.fn().mockResolvedValue(undefined),
    handleCallback: vi.fn().mockResolvedValue(undefined),
    getToken: vi.fn().mockResolvedValue("t"),
    signOut: vi.fn().mockResolvedValue(undefined),
    removeUser: vi.fn().mockResolvedValue(undefined),
  };
}

// サーバの代わり。未読数はワークスペースごと、自分のロールは myRole で変える
function server(
  opts: {
    me?: Schemas["Me"];
    myRole?: Schemas["WorkspaceRole"];
    unread?: Record<string, number>;
    workspaces?: Schemas["Workspace"][];
  } = {},
) {
  const unread = opts.unread ?? { w1: 3, w2: 2, w3: 0 };
  const workspaces = opts.workspaces ?? [ws1, ws2, ws3];
  const routes: FakeRoutes = {
    POST: { "/api/session": () => ({ data: opts.me ?? me }) },
    GET: {
      "/api/workspaces": () => ({ data: workspaces }),
      "/api/workspaces/{workspaceId}": (init) => {
        const found = workspaces.find((w) => w.id === wsOf(init));
        if (found === undefined) throw new ApiError(404, "not_found", "not found");
        return { data: found };
      },
      "/api/workspaces/{workspaceId}/members": () => ({
        data: [
          member("u1", opts.myRole ?? "admin"),
          member("u2", "member"),
          member("a1", "member", "agent"),
          // サービスアカウントは人数に数えない
          { ...member("sa", "member"), serviceAccount: true, automation: true },
        ],
      }),
      "/api/workspaces/{workspaceId}/projects": () => ({
        data: [project("p1", "Web 画面", "public"), project("p2", "サーバー基盤", "private")],
      }),
      "/api/workspaces/{workspaceId}/teams": () => ({
        data: [{ id: "t1", name: "基盤", members: [] }],
      }),
      "/api/workspaces/{workspaceId}/notifications/unread-count": (init) => ({
        data: { count: unread[wsOf(init)] ?? 0 },
      }),
      // 受信箱の一覧
      "/api/workspaces/{workspaceId}/notifications": () => ({ data: [] }),
      // マイタスク
      "/api/workspaces/{workspaceId}/my-tasks": () => ({ data: [] }),
      "/api/workspaces/{workspaceId}/statuses": () => ({ data: [] }),
      "/api/workspaces/{workspaceId}/labels": () => ({ data: [] }),
      "/api/me/invitations": () => ({ data: [] }),
      "/api/workspaces/{workspaceId}/search": () => ({ data: { tasks: [], comments: [] } }),
    },
  };
  return routes;
}

function setup(
  path: string,
  routes: FakeRoutes,
  auth: Auth = fakeAuth(),
  // 既定は MCP が有効。{} を渡すと MCP の無い relaydesk を描く
  opts: { mcpUrl?: string } = { mcpUrl: "https://mcp.relaydesk.example/mcp" },
) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const router = createAppRouter(createMemoryHistory({ initialEntries: [path] }));
  render(
    <AppProviders api={fakeApi(routes)} auth={auth} mcpUrl={opts.mcpUrl} queryClient={queryClient}>
      <RouterProvider router={router} />
    </AppProviders>,
  );
  const pathname = () => router.state.location.pathname;
  return { router, queryClient, pathname, auth };
}

async function sidebar() {
  return within(await screen.findByRole("navigation", { name: "メインメニュー" }));
}

beforeEach(() => {
  localStorage.clear();
  mockMatchMedia(false);
});
afterEach(() => {
  cleanup();
  clearNotice();
  document.title = "";
  delete document.documentElement.dataset.theme;
});

describe("サイドメニュー", () => {
  it("デザイン §8.1 の順で並ぶ(ワークスペースの枠 / 受信箱・マイタスク・検索 / プロジェクト / ワークスペース / 自分)", async () => {
    setup("/w/w1/inbox", server());
    const nav = await sidebar();
    await nav.findByRole("link", { name: /サーバー基盤/ });
    const order = [
      nav.getByRole("button", { name: "ワークスペースを切り替える(現在: 開発チーム)" }),
      nav.getByRole("link", { name: /Inbox/ }),
      nav.getByRole("link", { name: "マイタスク" }),
      nav.getByRole("button", { name: /検索/ }),
      nav.getByText("プロジェクト"),
      nav.getByRole("link", { name: /Web 画面/ }),
      nav.getByText("ワークスペース"),
      nav.getByRole("link", { name: "設定" }),
      nav.getByText("佐藤 花子"),
      nav.getByRole("button", { name: "アカウントのメニュー" }),
    ];
    for (let i = 1; i < order.length; i++) {
      expect(order[i - 1].compareDocumentPosition(order[i]) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    }
    expect(nav.getByRole("link", { name: /Inbox/ }).getAttribute("aria-current")).toBe("page");
    // チームとエージェントは設定の中だけに置く(サイドメニューには出さない)
    expect(nav.queryByRole("link", { name: /チーム/ })).toBeNull();
    expect(nav.queryByRole("link", { name: /エージェント/ })).toBeNull();
    // メンバーは人だけ数える(サービスアカウントを除く)
    expect(nav.getByText("メンバー 2 人")).toBeTruthy();
  });

  it("Inbox のバッジは未読数で、「他 N」は他のワークスペースの未読の合計", async () => {
    setup("/w/w1/inbox", server({ unread: { w1: 3, w2: 2, w3: 4 } }));
    const nav = await sidebar();
    await waitFor(() => expect(nav.getByRole("link", { name: /Inbox/ }).textContent).toContain("3"));
    expect(await nav.findByText("他 6")).toBeTruthy();
  });

  it("他のワークスペースの未読が 0 なら「他」を出さない", async () => {
    setup("/w/w1/inbox", server({ unread: { w1: 3, w2: 0, w3: 0 } }));
    const nav = await sidebar();
    await waitFor(() => expect(nav.getByRole("link", { name: /Inbox/ }).textContent).toContain("3"));
    expect(nav.queryByText(/^他/)).toBeNull();
  });

  it("非公開のプロジェクトにだけ鍵(aria-label=非公開)が付く", async () => {
    setup("/w/w1/inbox", server());
    const nav = await sidebar();
    const priv = await nav.findByRole("link", { name: /サーバー基盤/ });
    expect(within(priv).getByRole("img", { name: "非公開" })).toBeTruthy();
    expect(within(nav.getByRole("link", { name: /Web 画面/ })).queryByRole("img", { name: "非公開" })).toBeNull();
  });

  it("アーカイブ済みのプロジェクトは並べない", async () => {
    const routes = server();
    routes.GET = {
      ...routes.GET,
      "/api/workspaces/{workspaceId}/projects": () => ({
        data: [project("p1", "Web 画面", "public"), { ...project("p2", "終わった案件", "public"), archived: true }],
      }),
    };
    setup("/w/w1/inbox", routes);
    const nav = await sidebar();
    expect(await nav.findByRole("link", { name: /Web 画面/ })).toBeTruthy();
    expect(nav.queryByRole("link", { name: /終わった案件/ })).toBeNull();
  });

  it("アーカイブ済みが 1 件以上あるときだけ、一覧ページへのリンクが出る", async () => {
    const routes = server();
    routes.GET = {
      ...routes.GET,
      "/api/workspaces/{workspaceId}/projects": () => ({
        data: [project("p1", "Web 画面", "public"), { ...project("p2", "終わった案件", "public"), archived: true }],
      }),
    };
    const { pathname } = setup("/w/w1/inbox", routes);
    const nav = await sidebar();
    await userEvent.click(await nav.findByRole("link", { name: "アーカイブ済み(1)" }));
    await waitFor(() => expect(pathname()).toBe("/w/w1/projects/archived"));
  });

  it("アーカイブ済みが 0 件なら一覧ページへのリンクは出ない", async () => {
    setup("/w/w1/inbox", server());
    const nav = await sidebar();
    await nav.findByRole("link", { name: /Web 画面/ });
    expect(nav.queryByRole("link", { name: /アーカイブ済み/ })).toBeNull();
  });

  it("プロジェクトのリンクにステータスが読み上げられるアイコンが付く", async () => {
    setup("/w/w1/inbox", server());
    const nav = await sidebar();
    const link = await nav.findByRole("link", { name: /Web 画面/ });
    expect(within(link).getByRole("img", { name: "In Progress" })).toBeTruthy();
  });

  it("項目を押すとその画面へ移る", async () => {
    const { pathname } = setup("/w/w1/inbox", server());
    const nav = await sidebar();
    await userEvent.click(nav.getByRole("link", { name: "マイタスク" }));
    await waitFor(() => expect(pathname()).toBe("/w/w1/my-tasks"));
    expect(await screen.findByRole("heading", { name: "マイタスク" })).toBeTruthy();
    expect(nav.getByRole("link", { name: "マイタスク" }).getAttribute("aria-current")).toBe("page");
  });

  it.each([
    ["admin", true],
    ["member", true],
    ["viewer", false],
  ] as const)("プロジェクトの作成の + は %s に出る: %s", async (role, shown) => {
    setup("/w/w1/inbox", server({ myRole: role }));
    const nav = await sidebar();
    await nav.findByRole("link", { name: /Web 画面/ });
    await waitFor(() => expect(nav.queryByRole("button", { name: "プロジェクトを作る" }) !== null).toBe(shown));
  });

  it("+ で作成のダイアログを開き、作ったプロジェクトのタスクへ移る", async () => {
    const routes = server();
    routes.POST = {
      ...routes.POST,
      "/api/workspaces/{workspaceId}/projects": () => ({ data: project("p9", "新しいプロジェクト", "public") }),
    };
    const { pathname } = setup("/w/w1/inbox", routes);
    const nav = await sidebar();
    await userEvent.click(await nav.findByRole("button", { name: "プロジェクトを作る" }));
    const dialog = await screen.findByRole("dialog", { name: "プロジェクトを作る" });
    await userEvent.type(within(dialog).getByRole("textbox", { name: "キー" }), "NEW");
    await userEvent.type(within(dialog).getByRole("textbox", { name: "名前" }), "新しいプロジェクト");
    await userEvent.click(within(dialog).getByRole("button", { name: "作る" }));
    await waitFor(() => expect(pathname()).toBe("/w/w1/projects/p9/tasks"));
    expect(screen.queryByRole("dialog", { name: "プロジェクトを作る" })).toBeNull();
  });
});

describe("ワークスペースの切り替え", () => {
  it("別のワークスペースを選ぶと /w/<id>/inbox へ行き、最後に開いたワークスペースが変わる", async () => {
    const { pathname } = setup("/w/w1/my-tasks", server());
    const nav = await sidebar();
    await userEvent.click(nav.getByRole("button", { name: /ワークスペースを切り替える/ }));
    await userEvent.click(await screen.findByRole("menuitemcheckbox", { name: "運用チーム" }));
    await waitFor(() => expect(pathname()).toBe("/w/w2/inbox"));
    await waitFor(() => expect(localStorage.getItem("relaydesk.lastWorkspaceId")).toBe("w2"));
  });
});

describe("アカウントのメニュー", () => {
  it("「ダーク」を選ぶと data-theme=dark になり、localStorage に残る", async () => {
    setup("/w/w1/inbox", server());
    const nav = await sidebar();
    await userEvent.click(nav.getByRole("button", { name: "アカウントのメニュー" }));
    await userEvent.click(await screen.findByRole("menuitemcheckbox", { name: "ダーク" }));
    expect(document.documentElement.dataset.theme).toBe("dark");
    expect(localStorage.getItem("relaydesk.theme")).toBe("dark");
  });

  it("「サインアウト」で auth.signOut の後 /welcome へ移る", async () => {
    const { pathname, auth } = setup("/w/w1/inbox", server());
    const nav = await sidebar();
    await userEvent.click(nav.getByRole("button", { name: "アカウントのメニュー" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "サインアウト" }));
    await waitFor(() => expect(pathname()).toBe("/welcome"));
    expect(auth.signOut).toHaveBeenCalledTimes(1);
  });

  it("IdP へ移るサインアウト(解決しない)の間は画面を離れず、キャッシュも消さない", async () => {
    const auth = fakeAuth();
    vi.mocked(auth.signOut).mockReturnValue(new Promise<void>(() => {}));
    const { pathname, queryClient } = setup("/w/w1/inbox", server(), auth);
    const nav = await sidebar();
    await userEvent.click(nav.getByRole("button", { name: "アカウントのメニュー" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "サインアウト" }));
    await waitFor(() => expect(auth.signOut).toHaveBeenCalledTimes(1));
    expect(pathname()).toBe("/w/w1/inbox");
    expect(queryClient.getQueryData(["workspaces"])).toBeDefined();
  });

  it("「システム管理」はシステム管理者にだけ出る", async () => {
    setup("/w/w1/inbox", server());
    const nav = await sidebar();
    await userEvent.click(nav.getByRole("button", { name: "アカウントのメニュー" }));
    await screen.findByRole("menuitem", { name: "サインアウト" });
    expect(screen.queryByRole("menuitem", { name: "システム管理" })).toBeNull();
  });

  it("「接続中のアプリ」は MCP の URL があるときだけ出る", async () => {
    setup("/w/w1/inbox", server());
    await userEvent.click((await sidebar()).getByRole("button", { name: "アカウントのメニュー" }));
    expect(await screen.findByRole("menuitem", { name: "接続中のアプリ" })).toBeTruthy();
    cleanup();

    setup("/w/w1/inbox", server(), fakeAuth(), {});
    await userEvent.click((await sidebar()).getByRole("button", { name: "アカウントのメニュー" }));
    await screen.findByRole("menuitem", { name: "サインアウト" });
    expect(screen.queryByRole("menuitem", { name: "接続中のアプリ" })).toBeNull();
  });

  it("システム管理者は「システム管理」から /admin へ移れる", async () => {
    const routes = server({ me: { ...me, systemAdmin: true } });
    routes.GET!["/api/system/admins"] = () => ({ data: [] });
    const { pathname } = setup("/w/w1/inbox", routes);
    const nav = await sidebar();
    await userEvent.click(nav.getByRole("button", { name: "アカウントのメニュー" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "システム管理" }));
    await waitFor(() => expect(pathname()).toBe("/admin"));
  });
});

describe("タブのタイトル", () => {
  it("未読があれば (3) Inbox - relaydesk", async () => {
    setup("/w/w1/inbox", server({ unread: { w1: 3 } }));
    await waitFor(() => expect(document.title).toBe("(3) Inbox - relaydesk"));
  });

  it("未読が 0 なら括弧を付けない", async () => {
    setup("/w/w1/inbox", server({ unread: { w1: 0 } }));
    await screen.findByRole("navigation", { name: "メインメニュー" });
    await waitFor(() => expect(document.title).toBe("Inbox - relaydesk"));
  });

  it("画面を移ると画面名が変わる", async () => {
    setup("/w/w1/my-tasks", server({ unread: { w1: 0 } }));
    await waitFor(() => expect(document.title).toBe("マイタスク - relaydesk"));
  });

  it("アーカイブ済みの一覧はプロジェクト名ではなく画面名にする", async () => {
    setup("/w/w1/projects/archived", server({ unread: { w1: 0 } }));
    await waitFor(() => expect(document.title).toBe("アーカイブ済みのプロジェクト - relaydesk"));
  });
});

describe("スマホの幅", () => {
  it("サイドメニューの代わりに下部メニュー(Inbox・マイタスク・プロジェクト・検索)を出し、「プロジェクト」は一覧へ", async () => {
    mockMatchMedia(true);
    const { pathname } = setup("/w/w1/inbox", server());
    const bottom = within(await screen.findByRole("navigation", { name: "下部メニュー" }));
    expect(screen.queryByRole("navigation", { name: "メインメニュー" })).toBeNull();
    const items = bottom.getAllByRole("listitem").map((li) => li.textContent?.replace(/\d+/g, ""));
    expect(items).toEqual(["Inbox", "マイタスク", "プロジェクト", "検索"]);
    await waitFor(() => expect(bottom.getByRole("link", { name: /Inbox/ }).textContent).toContain("3"));
    await userEvent.click(bottom.getByRole("link", { name: "プロジェクト" }));
    await waitFor(() => expect(pathname()).toBe("/w/w1/projects"));
  });

  it("下部メニューの「検索」で検索のダイアログが開く", async () => {
    mockMatchMedia(true);
    setup("/w/w1/inbox", server());
    const bottom = within(await screen.findByRole("navigation", { name: "下部メニュー" }));
    await userEvent.click(bottom.getByRole("button", { name: "検索" }));
    expect(await screen.findByRole("dialog", { name: "検索" })).toBeTruthy();
  });

  // 上部の帯(サイドメニューの先頭のワークスペースの枠と、下のアカウントのメニューの代わり)
  async function topBar() {
    return within(await screen.findByRole("banner", { name: "ワークスペースとアカウント" }));
  }

  it("上部の帯でワークスペースを切り替えられる", async () => {
    mockMatchMedia(true);
    const { pathname } = setup("/w/w1/inbox", server());
    const bar = await topBar();
    await userEvent.click(await bar.findByRole("button", { name: "ワークスペースを切り替える(現在: 開発チーム)" }));
    await userEvent.click(await screen.findByRole("menuitemcheckbox", { name: "運用チーム" }));
    await waitFor(() => expect(pathname()).toBe("/w/w2/inbox"));
  });

  it("上部の帯のアカウントのメニューからサインアウトできる", async () => {
    mockMatchMedia(true);
    const { pathname, auth } = setup("/w/w1/inbox", server());
    const bar = await topBar();
    await userEvent.click(bar.getByRole("button", { name: "アカウントのメニュー" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "サインアウト" }));
    await waitFor(() => expect(pathname()).toBe("/welcome"));
    expect(auth.signOut).toHaveBeenCalledTimes(1);
  });

  it("上部の帯のアカウントのメニューでテーマを変えられる", async () => {
    mockMatchMedia(true);
    setup("/w/w1/inbox", server());
    const bar = await topBar();
    await userEvent.click(bar.getByRole("button", { name: "アカウントのメニュー" }));
    await userEvent.click(await screen.findByRole("menuitemcheckbox", { name: "ダーク" }));
    expect(document.documentElement.dataset.theme).toBe("dark");
  });

  it("システム管理者は上部の帯のアカウントのメニューから /admin へ移れる", async () => {
    mockMatchMedia(true);
    const routes = server({ me: { ...me, systemAdmin: true } });
    routes.GET!["/api/system/admins"] = () => ({ data: [] });
    const { pathname } = setup("/w/w1/inbox", routes);
    const bar = await topBar();
    await userEvent.click(bar.getByRole("button", { name: "アカウントのメニュー" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "システム管理" }));
    await waitFor(() => expect(pathname()).toBe("/admin"));
  });

  it("広い画面では上部の帯を出さない", async () => {
    setup("/w/w1/inbox", server());
    await sidebar();
    expect(screen.queryByRole("banner", { name: "ワークスペースとアカウント" })).toBeNull();
  });
});

describe("検索", () => {
  it("/ で検索のダイアログが開き、検索欄にフォーカスがある(/ は入らない)", async () => {
    setup("/w/w1/inbox", server());
    await sidebar();
    await userEvent.keyboard("/");
    await screen.findByRole("dialog", { name: "検索" });
    const box = screen.getByRole("combobox", { name: "タスクとコメントを検索" }) as HTMLInputElement;
    expect(document.activeElement).toBe(box);
    expect(box.value).toBe("");
  });

  it("サイドメニューの「検索」で検索のダイアログが開く", async () => {
    setup("/w/w1/inbox", server());
    const nav = await sidebar();
    await userEvent.click(nav.getByRole("button", { name: /検索/ }));
    expect(await screen.findByRole("dialog", { name: "検索" })).toBeTruthy();
  });
});

describe("ショートカット", () => {
  it("? でショートカットの一覧(デザイン §7 の 8 つと、複数選択の X)が開く", async () => {
    setup("/w/w1/inbox", server());
    await sidebar();
    await userEvent.keyboard("?");
    const dialog = within(await screen.findByRole("dialog", { name: "キーボードショートカット" }));
    expect(dialog.getAllByRole("listitem")).toHaveLength(9);
    for (const label of ["新規タスク", "下へ・上へ", "ステータス", "担当者", "選択", "検索", "一覧", "開く", "閉じる"]) {
      expect(dialog.getByText(label)).toBeTruthy();
    }
  });
});

describe("所属 0 の画面", () => {
  it("/invitations からもサインアウトできる", async () => {
    const { pathname, auth } = setup("/invitations", server({ workspaces: [] }));
    await userEvent.click(await screen.findByRole("button", { name: "サインアウト" }));
    await waitFor(() => expect(pathname()).toBe("/welcome"));
    expect(auth.signOut).toHaveBeenCalledTimes(1);
  });
});
