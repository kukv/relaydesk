import type { DragEndEvent } from "@dnd-kit/core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ComponentProps, ReactNode } from "react";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { clearNotice, useNotice } from "../../app/notice";
import { fakeApi, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { projectRoutes, sampleProjectOnlyProperty } from "../../testing/projectRoutes";
import {
  sampleMembers,
  sampleProject,
  sampleProperties,
  sampleServiceAccount,
  sampleStatuses,
  sampleTeams,
  sampleWorkspace,
} from "../../testing/samples";
import { settingsRoutes } from "../../testing/settingsRoutes";
import { ProjectSettingsTab } from "../project/ProjectSettingsTab";
import { PropertiesSection } from "./PropertiesSection";
import { SettingsLayout, type SettingsSectionKey } from "./SettingsLayout";
import { TeamsPage } from "./TeamsPage";
import { propertyPatch, reorder, splitInvitations, statusDropOrder } from "./useSettings";

// jsdom は要素の大きさを持たないので、実際のドラッグはしない。
// DndContext に渡したドロップを受ける関数(onDragEnd)を、枠の id ごとに横取りして直接呼ぶ
const dnd = vi.hoisted(() => ({ onDragEnd: new Map<string, ((e: DragEndEvent) => void) | undefined>() }));
vi.mock("@dnd-kit/core", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@dnd-kit/core")>();
  function DndContext(props: ComponentProps<typeof actual.DndContext>) {
    dnd.onDragEnd.set(String(props.id), props.onDragEnd);
    return <actual.DndContext {...props} />;
  }
  return { ...actual, DndContext };
});

function drop(area: string, activeId: string, overId: string) {
  act(() => dnd.onDragEnd.get(area)?.({ active: { id: activeId }, over: { id: overId } } as unknown as DragEndEvent));
}

const ws = sampleWorkspace.id;
const [hanako, ichiro, misaki] = sampleMembers;
const [frontend] = sampleTeams;
const [backlog, todo, doing, onHold, review, done, cancel, duplicate] = sampleStatuses;
const [priority, estimate, oldCategory] = sampleProperties;
const [high, middle, low, held] = priority.options;

type Params = { params: { path: Record<string, string> }; body?: unknown };

function spy(routes: FakeRoutes, method: keyof FakeRoutes, path: string) {
  const original = routes[method]?.[path] as FakeRoute;
  const fn = vi.fn(original);
  routes[method] = { ...routes[method], [path]: fn };
  return fn;
}

const bodyOf = (fn: ReturnType<typeof vi.fn>, call = 0) => (fn.mock.calls[call][0] as Params).body;
const pathOf = (fn: ReturnType<typeof vi.fn>, call = 0) => (fn.mock.calls[call][0] as Params).params.path;

function NoticeText() {
  return <p data-testid="notice">{useNotice()?.message}</p>;
}

function setup(ui: ReactNode, routes: FakeRoutes) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        {ui}
        <NoticeText />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  return { client };
}

function openSection(section: SettingsSectionKey, routes: FakeRoutes, onNavigate = vi.fn()) {
  const result = setup(<SettingsLayout workspaceId={ws} section={section} onNavigate={onNavigate} />, routes);
  return { ...result, onNavigate };
}

const user = () => userEvent.setup();
const notice = () => screen.getByTestId("notice").textContent;

// Radix の Select は開くときに jsdom に無い関数を呼ぶ
beforeAll(() => {
  Element.prototype.scrollIntoView ??= () => {};
  Element.prototype.hasPointerCapture ??= () => false;
  Element.prototype.releasePointerCapture ??= () => {};
  // Radix の Checkbox が要素の大きさの監視に使う
  globalThis.ResizeObserver ??= class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
});

afterEach(() => {
  cleanup();
  clearNotice();
  dnd.onDragEnd.clear();
});

describe("純粋な関数", () => {
  it("reorder は from 番目を to 番目へ動かす(元は変えない)", () => {
    const ids = ["a", "b", "c", "d"];
    expect(reorder(ids, 0, 2)).toEqual(["b", "c", "a", "d"]);
    expect(reorder(ids, 3, 1)).toEqual(["a", "d", "b", "c"]);
    expect(ids).toEqual(["a", "b", "c", "d"]);
  });

  it("statusDropOrder は同じ分類の中だけで動かし、全体の並びを返す", () => {
    expect(statusDropOrder(sampleStatuses, duplicate.id, cancel.id)).toEqual([
      backlog.id,
      todo.id,
      doing.id,
      onHold.id,
      review.id,
      done.id,
      duplicate.id,
      cancel.id,
    ]);
    // 別の分類の上・同じ位置には送らない
    expect(statusDropOrder(sampleStatuses, todo.id, doing.id)).toBeNull();
    expect(statusDropOrder(sampleStatuses, todo.id, todo.id)).toBeNull();
  });

  it("propertyPatch は選択型ならアーカイブ済みを含む既存の選択肢をすべて ID つきで載せる", () => {
    expect(propertyPatch(priority, { name: "重要度" })).toEqual({
      name: "重要度",
      archived: false,
      options: priority.options.map(({ id, name, color, archived }) => ({ id, name, color, archived })),
    });
    // 選択型でなければ options を載せない
    expect(propertyPatch(estimate, { archived: true })).toEqual({ name: estimate.name, archived: true });
  });

  it("splitInvitations は未処理と期限切れに分け、承認・取り消し済みは出さない", () => {
    const { state } = settingsRoutes();
    const { pending, expired } = splitInvitations(state.invitations);
    expect(pending.map((i) => i.email)).toEqual(["kato@example.test"]);
    expect(expired.map((i) => i.email)).toEqual(["ito@example.test"]);
  });
});

describe("SettingsLayout", () => {
  it("サブメニューに 11 個の項目を並べ、チームとエージェントも設定の枠の中の節へ行く", async () => {
    const { routes } = settingsRoutes();
    const { onNavigate } = openSection("statuses", routes);
    expect(await screen.findByRole("heading", { level: 1, name: "ワークスペース設定" })).toBeTruthy();
    const nav = screen.getByRole("navigation", { name: "設定の項目" });
    // GitHub 連携は有効と分かってから出す
    await within(nav).findByRole("link", { name: "GitHub 連携" });
    const links = within(nav).getAllByRole("link");
    expect(links.map((a) => a.textContent)).toEqual([
      "一般",
      "メンバー",
      "チーム",
      "ステータス",
      "ラベル",
      "カスタムプロパティ",
      "エージェント",
      "サービスアカウント",
      "使用量",
      "ルール",
      "GitHub 連携",
    ]);
    expect(links.map((a) => a.getAttribute("href"))).toEqual([
      `/w/${ws}/settings/general`,
      `/w/${ws}/settings/members`,
      `/w/${ws}/settings/teams`,
      `/w/${ws}/settings/statuses`,
      `/w/${ws}/settings/labels`,
      `/w/${ws}/settings/properties`,
      `/w/${ws}/settings/agents`,
      `/w/${ws}/settings/service-accounts`,
      `/w/${ws}/settings/usage`,
      `/w/${ws}/settings/rules`,
      `/w/${ws}/settings/github`,
    ]);
    expect(within(nav).getByRole("link", { name: "ステータス" }).getAttribute("aria-current")).toBe("page");
    await user().click(within(nav).getByRole("link", { name: "チーム" }));
    expect(onNavigate).toHaveBeenCalledWith(`/w/${ws}/settings/teams`);
  });

  it("GitHub 連携が無効ならメニューに「GitHub 連携」を出さず、URL で開いたら設定されていないと伝える", async () => {
    const { routes } = settingsRoutes({ github: { enabled: false } });
    openSection("github", routes);
    expect(await screen.findByText("この環境では GitHub 連携が設定されていません")).toBeTruthy();
    const nav = screen.getByRole("navigation", { name: "設定の項目" });
    expect(within(nav).getAllByRole("link").map((a) => a.textContent)).not.toContain("GitHub 連携");
    expect(within(nav).getAllByRole("link")).toHaveLength(10);
  });
});

describe("一般", () => {
  it("名前だけ直しても、今の説明を載せて送り(全置換)、ワークスペースの一覧も取り直す", async () => {
    const { routes } = settingsRoutes();
    const patch = spy(routes, "PATCH", "/api/workspaces/{workspaceId}");
    const { client } = openSection("general", routes);
    const list = vi.fn(() => []);
    await client.fetchQuery({ queryKey: ["workspaces"], queryFn: list });
    const u = user();
    const name = await screen.findByRole("textbox", { name: "名前" });
    await u.clear(name);
    await u.type(name, "開発部");
    await u.click(screen.getByRole("button", { name: "変更を保存" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(bodyOf(patch)).toEqual({ name: "開発部", description: sampleWorkspace.description });
    // サイドメニューの切り替えが見ている一覧も取り直す(見ている間は取り直しに走る)
    await waitFor(() => expect(client.getQueryState(["workspaces"])?.isInvalidated).toBe(true));
    expect(await screen.findByText("開発部 / 設定")).toBeTruthy();
  });

  it("admin でなければ値を読むだけ", async () => {
    const { routes } = settingsRoutes({ role: "member" });
    openSection("general", routes);
    expect(await screen.findByText(sampleWorkspace.name)).toBeTruthy();
    expect(screen.queryByRole("textbox", { name: "名前" })).toBeNull();
    expect(screen.queryByRole("button", { name: "変更を保存" })).toBeNull();
  });
});

describe("メンバー", () => {
  it("ロールを変える(Viewer は選べない)と、一覧を取り直す", async () => {
    const { routes } = settingsRoutes();
    const patch = spy(routes, "PATCH", "/api/workspaces/{workspaceId}/members/{principalId}");
    openSection("members", routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: `${ichiro.displayName} のロール: メンバー` }));
    expect(screen.getAllByRole("menuitemcheckbox").map((i) => i.textContent)).toEqual(["管理者", "メンバー"]);
    await u.click(screen.getByRole("menuitemcheckbox", { name: "管理者" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(pathOf(patch)).toMatchObject({ principalId: ichiro.principal.id });
    expect(bodyOf(patch)).toEqual({ role: "admin" });
    expect(await screen.findByRole("button", { name: `${ichiro.displayName} のロール: 管理者` })).toBeTruthy();
  });

  it("サービスアカウントは「サービスアカウント」の印付きで出し、ロールの変更と外す操作は出さない", async () => {
    openSection("members", settingsRoutes({ serviceAccount: sampleServiceAccount }).routes);
    const list = await screen.findByRole("list", { name: "メンバーの一覧" });
    const row = (await within(list).findByText(sampleServiceAccount.displayName)).closest("li")!;
    expect(within(row).getByText("サービスアカウント")).toBeTruthy();
    expect(within(row).getByText("メンバー")).toBeTruthy();
    expect(within(row).queryByRole("button")).toBeNull();
    // ほかの人は今どおり変えられる
    expect(screen.getByRole("button", { name: `${ichiro.displayName} のロール: メンバー` })).toBeTruthy();
  });

  it("自分のロールを下げるときだけ確かめる(キャンセルなら送らない)", async () => {
    const { routes } = settingsRoutes();
    const patch = spy(routes, "PATCH", "/api/workspaces/{workspaceId}/members/{principalId}");
    openSection("members", routes);
    const u = user();
    const mine = `${hanako.displayName} のロール: 管理者`;
    await u.click(await screen.findByRole("button", { name: mine }));
    await u.click(screen.getByRole("menuitemcheckbox", { name: "メンバー" }));
    let dialog = await screen.findByRole("dialog", { name: "自分のロールを変えますか" });
    await u.click(within(dialog).getByRole("button", { name: "キャンセル" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(patch).not.toHaveBeenCalled();

    await u.click(screen.getByRole("button", { name: mine }));
    await u.click(screen.getByRole("menuitemcheckbox", { name: "メンバー" }));
    dialog = await screen.findByRole("dialog", { name: "自分のロールを変えますか" });
    await u.click(within(dialog).getByRole("button", { name: "メンバーにする" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(pathOf(patch)).toMatchObject({ principalId: hanako.principal.id });
    expect(bodyOf(patch)).toEqual({ role: "member" });
  });

  it("Viewer の人は今のロールを出すが、Viewer を選ぶ項目は無い", async () => {
    const { routes } = settingsRoutes();
    openSection("members", routes);
    await user().click(await screen.findByRole("button", { name: `${misaki.displayName} のロール: 閲覧者` }));
    expect(screen.getAllByRole("menuitemcheckbox").map((i) => i.textContent)).toEqual(["管理者", "メンバー"]);
  });

  it("確かめてからメンバーを外す", async () => {
    const { routes } = settingsRoutes();
    const del = spy(routes, "DELETE", "/api/workspaces/{workspaceId}/members/{principalId}");
    openSection("members", routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: `${ichiro.displayName} を外す` }));
    const dialog = await screen.findByRole("dialog", { name: "メンバーを外しますか" });
    await u.click(within(dialog).getByRole("button", { name: "外す" }));
    await waitFor(() => expect(del).toHaveBeenCalledTimes(1));
    expect(pathOf(del)).toMatchObject({ principalId: ichiro.principal.id });
    await waitFor(() => expect(screen.queryByText(ichiro.displayName)).toBeNull());
    // 自分は外せない(脱退は別の操作)
    expect(screen.queryByRole("button", { name: `${hanako.displayName} を外す` })).toBeNull();
  });

  it("メールで招待し、未処理の招待に出す", async () => {
    const { routes } = settingsRoutes();
    const post = spy(routes, "POST", "/api/workspaces/{workspaceId}/invitations");
    openSection("members", routes);
    const u = user();
    await u.type(await screen.findByRole("textbox", { name: "メールアドレス" }), "new@example.test");
    await u.click(screen.getByRole("button", { name: "招待する" }));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect(bodyOf(post)).toEqual({ email: "new@example.test" });
    const pending = screen.getByRole("list", { name: "未処理の招待" });
    expect(await within(pending).findByText("new@example.test")).toBeTruthy();
    expect((screen.getByRole("textbox", { name: "メールアドレス" }) as HTMLInputElement).value).toBe("");
  });

  it("招待は未処理と期限切れに分けて出し、期限切れを再送・未処理を確かめてから取り消す", async () => {
    const { routes } = settingsRoutes();
    const resend = spy(routes, "POST", "/api/workspaces/{workspaceId}/invitations/{invitationId}/resend");
    const revoke = spy(routes, "DELETE", "/api/workspaces/{workspaceId}/invitations/{invitationId}");
    openSection("members", routes);
    const pending = await screen.findByRole("list", { name: "未処理の招待" });
    const expired = screen.getByRole("list", { name: "期限切れの招待" });
    expect(within(pending).getByText("kato@example.test")).toBeTruthy();
    expect(within(expired).getByText("ito@example.test")).toBeTruthy();
    expect(screen.queryByText("suzuki@example.test")).toBeNull();
    expect(screen.queryByText("old@example.test")).toBeNull();

    const u = user();
    await u.click(within(expired).getByRole("button", { name: "ito@example.test に再送" }));
    await waitFor(() => expect(resend).toHaveBeenCalledTimes(1));
    // 再送で期限が延び、未処理に移る
    expect(await within(pending).findByText("ito@example.test")).toBeTruthy();

    await u.click(within(pending).getByRole("button", { name: "kato@example.test の招待を取り消す" }));
    const dialog = await screen.findByRole("dialog", { name: "招待を取り消しますか" });
    await u.click(within(dialog).getByRole("button", { name: "取り消す" }));
    await waitFor(() => expect(revoke).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(screen.queryByText("kato@example.test")).toBeNull());
  });

  it("招待の 409 はサーバの文言を添えて伝える", async () => {
    const { routes } = settingsRoutes();
    routes.POST = {
      ...routes.POST,
      "/api/workspaces/{workspaceId}/invitations": () => {
        throw new ApiError(409, "conflict", "pending invitation already exists");
      },
    };
    openSection("members", routes);
    const u = user();
    await u.type(await screen.findByRole("textbox", { name: "メールアドレス" }), "kato@example.test");
    await u.click(screen.getByRole("button", { name: "招待する" }));
    await waitFor(() => expect(notice()).toContain("pending invitation already exists"));
    expect(notice()).toContain("招待できませんでした");
  });

  it("admin でなければ一覧を読むだけで、招待は取らない", async () => {
    const { routes } = settingsRoutes({ role: "member" });
    const invitations = spy(routes, "GET", "/api/workspaces/{workspaceId}/invitations");
    openSection("members", routes);
    expect(await screen.findByText(ichiro.displayName)).toBeTruthy();
    expect(screen.queryAllByRole("button", { name: /のロール/ })).toHaveLength(0);
    expect(screen.queryAllByRole("button", { name: /を外す/ })).toHaveLength(0);
    expect(screen.queryByRole("textbox", { name: "メールアドレス" })).toBeNull();
    expect(invitations).not.toHaveBeenCalled();
  });
});

describe("チーム", () => {
  it("admin はチームを作り、名前を変え、確かめてから削除する", async () => {
    const { routes } = settingsRoutes();
    const post = spy(routes, "POST", "/api/workspaces/{workspaceId}/teams");
    const patch = spy(routes, "PATCH", "/api/workspaces/{workspaceId}/teams/{teamId}");
    const del = spy(routes, "DELETE", "/api/workspaces/{workspaceId}/teams/{teamId}");
    setup(<TeamsPage workspaceId={ws} />, routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: "チームを作る" }));
    const create = await screen.findByRole("dialog", { name: "チームを作る" });
    await u.type(within(create).getByRole("textbox", { name: "名前" }), "バックエンド");
    await u.click(within(create).getByRole("button", { name: "作る" }));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect(bodyOf(post)).toEqual({ name: "バックエンド" });
    expect(await screen.findByRole("region", { name: "バックエンド" })).toBeTruthy();

    await u.click(screen.getByRole("button", { name: `${frontend.name} のメニュー` }));
    await u.click(await screen.findByRole("menuitem", { name: "名前を変える" }));
    const rename = await screen.findByRole("dialog", { name: "チームの名前を変える" });
    const name = within(rename).getByRole("textbox", { name: "名前" });
    await u.clear(name);
    await u.type(name, "フロント");
    await u.click(within(rename).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(bodyOf(patch)).toEqual({ name: "フロント" });
    expect(await screen.findByRole("region", { name: "フロント" })).toBeTruthy();

    await u.click(screen.getByRole("button", { name: "フロント のメニュー" }));
    await u.click(await screen.findByRole("menuitem", { name: "削除" }));
    const confirm = await screen.findByRole("dialog", { name: "チームを削除しますか" });
    await u.click(within(confirm).getByRole("button", { name: "削除する" }));
    await waitFor(() => expect(del).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(screen.queryByRole("region", { name: "フロント" })).toBeNull());
  });

  it("admin はメンバーを足し、外せる", async () => {
    const { routes } = settingsRoutes({ serviceAccount: sampleServiceAccount });
    const put = spy(routes, "PUT", "/api/workspaces/{workspaceId}/teams/{teamId}/members/{userId}");
    const del = spy(routes, "DELETE", "/api/workspaces/{workspaceId}/teams/{teamId}/members/{userId}");
    setup(<TeamsPage workspaceId={ws} />, routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: `${frontend.name} にメンバーを追加` }));
    const picker = await screen.findByRole("dialog", { name: `${frontend.name} にメンバーを追加` });
    // 入っている人とサービスアカウントは候補に出ない
    expect(within(picker).queryByRole("option", { name: ichiro.displayName })).toBeNull();
    expect(within(picker).queryByRole("option", { name: sampleServiceAccount.displayName })).toBeNull();
    await u.click(within(picker).getByRole("option", { name: misaki.displayName }));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(pathOf(put)).toMatchObject({ teamId: frontend.id, userId: misaki.principal.id });
    expect(bodyOf(put)).toEqual({ role: "member" });
    const team = screen.getByRole("region", { name: frontend.name });
    expect(await within(team).findByText(misaki.displayName)).toBeTruthy();

    await u.click(within(team).getByRole("button", { name: `${ichiro.displayName} を${frontend.name}から外す` }));
    await waitFor(() => expect(del).toHaveBeenCalledTimes(1));
    expect(pathOf(del)).toMatchObject({ teamId: frontend.id, userId: ichiro.principal.id });
    await waitFor(() => expect(within(team).queryByText(ichiro.displayName)).toBeNull());
  });

  it("admin はチームのメンバーをチームの管理者にし、外せる", async () => {
    const { routes } = settingsRoutes();
    const put = spy(routes, "PUT", "/api/workspaces/{workspaceId}/teams/{teamId}/members/{userId}");
    setup(<TeamsPage workspaceId={ws} />, routes);
    const u = user();
    const team = await screen.findByRole("region", { name: frontend.name });
    await u.click(within(team).getByRole("button", { name: `${ichiro.displayName} のチームでの役割` }));
    await u.click(await screen.findByRole("menuitem", { name: "チームの管理者にする" }));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(pathOf(put)).toMatchObject({ teamId: frontend.id, userId: ichiro.principal.id });
    expect(bodyOf(put)).toEqual({ role: "admin" });
    const row = () => within(team).getByText(ichiro.displayName).closest("li")!;
    await waitFor(() => expect(within(row()).getByText("チームの管理者")).toBeTruthy());

    await u.click(within(team).getByRole("button", { name: `${ichiro.displayName} のチームでの役割` }));
    await u.click(await screen.findByRole("menuitem", { name: "チームの管理者から外す" }));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(2));
    expect(bodyOf(put, 1)).toEqual({ role: "member" });
    await waitFor(() => expect(within(row()).queryByText("チームの管理者")).toBeNull());
  });

  it("チーム管理者(admin でない)は自分のチームのメンバーだけ出し入れできる", async () => {
    const other = { id: "team-other", name: "運用", members: [{ userId: hanako.principal.id, displayName: hanako.displayName, role: "admin" as const }] };
    const mine = { ...frontend, members: [{ userId: ichiro.principal.id, displayName: ichiro.displayName, role: "admin" as const }] };
    const { routes } = settingsRoutes({ me: ichiro, teams: [mine, other] });
    setup(<TeamsPage workspaceId={ws} />, routes);
    expect(await screen.findByRole("button", { name: `${frontend.name} にメンバーを追加` })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "運用 にメンバーを追加" })).toBeNull();
    expect(screen.queryByRole("button", { name: `${hanako.displayName} を運用から外す` })).toBeNull();
    // チームの管理者の指名はワークスペースの admin だけ
    expect(screen.queryAllByRole("button", { name: /のチームでの役割/ })).toHaveLength(0);
    // 作成・名前の変更・削除は admin だけ
    expect(screen.queryByRole("button", { name: "チームを作る" })).toBeNull();
    expect(screen.queryByRole("button", { name: `${frontend.name} のメニュー` })).toBeNull();
  });

  it("ふつうのメンバー(チームの管理者でもない)は見るだけ", async () => {
    const { routes } = settingsRoutes({ me: ichiro });
    setup(<TeamsPage workspaceId={ws} />, routes);
    expect(await screen.findByRole("region", { name: frontend.name })).toBeTruthy();
    expect(screen.queryAllByRole("button", { name: /にメンバーを追加|のメニュー|から外す|チームを作る/ })).toHaveLength(0);
  });
});

describe("ステータス", () => {
  it("分類ごとに並べ、重複扱いに「重複」の印を付ける", async () => {
    const { routes } = settingsRoutes();
    openSection("statuses", routes);
    const backlog = await screen.findByRole("list", { name: "Backlog" });
    expect(within(backlog).getAllByRole("listitem").map((li) => li.textContent)).toEqual([
      expect.stringContaining("Backlog"),
    ]);
    const notStarted = screen.getByRole("list", { name: "ToDo" });
    expect(within(notStarted).getAllByRole("listitem").map((li) => li.textContent)).toEqual([
      expect.stringContaining("ToDo"),
    ]);
    const canceled = screen.getByRole("list", { name: "Cancel" });
    const rows = within(canceled).getAllByRole("listitem");
    expect(rows[0].textContent).not.toContain("重複");
    expect(rows[1].textContent).toContain("重複");
    expect(screen.getAllByRole("heading", { level: 3 }).map((h) => h.textContent)).toEqual([
      "Backlog",
      "ToDo",
      "In Progress",
      "On Hold",
      "In Review",
      "Done",
      "Cancel",
    ]);
  });

  it("同じ分類の中のドロップで、全体の並びを PUT /statuses/order に送る", async () => {
    const { routes } = settingsRoutes();
    const put = spy(routes, "PUT", "/api/workspaces/{workspaceId}/statuses/order");
    openSection("statuses", routes);
    expect(await screen.findByRole("button", { name: "Duplicate を並べ替え" })).toBeTruthy();
    drop("status-list", duplicate.id, done.id);
    drop("status-list", duplicate.id, cancel.id);
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(bodyOf(put)).toEqual({ ids: statusDropOrder(sampleStatuses, duplicate.id, cancel.id) });
    const canceled = screen.getByRole("list", { name: "Cancel" });
    await waitFor(() =>
      expect(within(canceled).getAllByRole("listitem")[0].textContent).toContain("Duplicate"),
    );
  });

  it("行の編集で名前と色を変える(既定の色は選択肢の中で選ばれている)", async () => {
    const { routes } = settingsRoutes();
    const patch = spy(routes, "PATCH", "/api/workspaces/{workspaceId}/statuses/{statusId}");
    openSection("statuses", routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: "Backlog のメニュー" }));
    await u.click(await screen.findByRole("menuitem", { name: "編集" }));
    expect(screen.queryByRole("radio", { name: "今の色" })).toBeNull();
    const current = screen.getByRole("radio", { name: "薄いスレート" }) as HTMLInputElement;
    expect(current.checked).toBe(true);
    const name = screen.getByRole("textbox", { name: "ステータス名" });
    await u.clear(name);
    await u.type(name, "アイデア");
    await u.click(screen.getByRole("radio", { name: "青" }));
    await u.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(pathOf(patch)).toMatchObject({ statusId: backlog.id });
    expect(bodyOf(patch)).toEqual({ name: "アイデア", color: "#2563EB", duplicate: false });
    expect(await screen.findByText("アイデア")).toBeTruthy();
  });

  it("分類にステータスを足す", async () => {
    const { routes } = settingsRoutes();
    const post = spy(routes, "POST", "/api/workspaces/{workspaceId}/statuses");
    openSection("statuses", routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: "In Progress にステータスを追加" }));
    await u.type(screen.getByRole("textbox", { name: "ステータス名" }), "検証中");
    await u.click(screen.getByRole("radio", { name: "紫" }));
    await u.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect(bodyOf(post)).toEqual({ name: "検証中", color: "#9333EA", category: "in_progress", duplicate: false });
    const inProgress = screen.getByRole("list", { name: "In Progress" });
    expect(await within(inProgress).findByText("検証中")).toBeTruthy();
  });

  it("キャンセル分類に「重複扱い」をオンで足すと、duplicate: true で送る", async () => {
    const { routes } = settingsRoutes();
    const post = spy(routes, "POST", "/api/workspaces/{workspaceId}/statuses");
    openSection("statuses", routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: "Cancel にステータスを追加" }));
    await u.type(screen.getByRole("textbox", { name: "ステータス名" }), "Dup");
    await u.click(screen.getByRole("checkbox", { name: "重複扱い" }));
    await u.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect(bodyOf(post)).toMatchObject({ name: "Dup", category: "canceled", duplicate: true });
  });

  it("既存の重複扱いを編集して名前だけ変えても、duplicate は true のまま", async () => {
    const { routes } = settingsRoutes();
    const patch = spy(routes, "PATCH", "/api/workspaces/{workspaceId}/statuses/{statusId}");
    openSection("statuses", routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: `${duplicate.name} のメニュー` }));
    await u.click(await screen.findByRole("menuitem", { name: "編集" }));
    expect(screen.getByRole("checkbox", { name: "重複扱い" }).getAttribute("aria-checked")).toBe("true");
    const name = screen.getByRole("textbox", { name: "ステータス名" });
    await u.clear(name);
    await u.type(name, "ダブり");
    await u.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(bodyOf(patch)).toMatchObject({ name: "ダブり", duplicate: true });
  });

  it("キャンセル以外の分類の追加フォームには「重複扱い」が出ない", async () => {
    const { routes } = settingsRoutes();
    openSection("statuses", routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: "In Progress にステータスを追加" }));
    expect(screen.queryByRole("checkbox", { name: "重複扱い" })).toBeNull();
  });

  it("使っている・分類の最後の 1 つのステータスの削除は、409 のサーバの文言を伝える", async () => {
    const { routes } = settingsRoutes();
    routes.DELETE = {
      ...routes.DELETE,
      "/api/workspaces/{workspaceId}/statuses/{statusId}": () => {
        throw new ApiError(409, "conflict", "status is used by tasks");
      },
    };
    openSection("statuses", routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: "In Progress のメニュー" }));
    await u.click(await screen.findByRole("menuitem", { name: "削除" }));
    const dialog = await screen.findByRole("dialog", { name: "ステータスを削除しますか" });
    await u.click(within(dialog).getByRole("button", { name: "削除する" }));
    await waitFor(() => expect(notice()).toContain("status is used by tasks"));
    expect(notice()).toContain("ステータスを削除できませんでした");
  });

  it("admin でなければ並べ替え・編集・追加を出さない", async () => {
    const { routes } = settingsRoutes({ role: "member" });
    openSection("statuses", routes);
    expect(await screen.findByRole("heading", { name: "Backlog" })).toBeTruthy();
    expect(screen.queryAllByRole("button", { name: /を並べ替え|のメニュー|ステータスを追加/ })).toHaveLength(0);
  });
});

describe("ラベル", () => {
  it("作る・名前と色を変える・確かめてから削除する", async () => {
    const { routes } = settingsRoutes();
    const post = spy(routes, "POST", "/api/workspaces/{workspaceId}/labels");
    const patch = spy(routes, "PATCH", "/api/workspaces/{workspaceId}/labels/{labelId}");
    const del = spy(routes, "DELETE", "/api/workspaces/{workspaceId}/labels/{labelId}");
    openSection("labels", routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: "ラベルを追加" }));
    await u.type(screen.getByRole("textbox", { name: "ラベル名" }), "改善");
    await u.click(screen.getByRole("radio", { name: "緑" }));
    await u.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect(bodyOf(post)).toEqual({ name: "改善", color: "#16A34A" });
    expect(await screen.findByText("改善")).toBeTruthy();

    await u.click(screen.getByRole("button", { name: "バグ のメニュー" }));
    await u.click(await screen.findByRole("menuitem", { name: "編集" }));
    const name = screen.getByRole("textbox", { name: "ラベル名" });
    await u.clear(name);
    await u.type(name, "不具合");
    await u.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(bodyOf(patch)).toEqual({ name: "不具合", color: "#dc2626" });
    expect(await screen.findByText("不具合")).toBeTruthy();

    await u.click(screen.getByRole("button", { name: "UI のメニュー" }));
    await u.click(await screen.findByRole("menuitem", { name: "削除" }));
    const dialog = await screen.findByRole("dialog", { name: "ラベルを削除しますか" });
    await u.click(within(dialog).getByRole("button", { name: "削除する" }));
    await waitFor(() => expect(del).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(screen.queryByText("UI")).toBeNull());
  });

  it("admin でなければ見るだけ", async () => {
    const { routes } = settingsRoutes({ role: "viewer" });
    openSection("labels", routes);
    expect(await screen.findByText("バグ")).toBeTruthy();
    expect(screen.queryAllByRole("button", { name: /ラベルを追加|のメニュー/ })).toHaveLength(0);
  });
});

describe("カスタムプロパティ(ワークスペース)", () => {
  it("8 つの型から選んで作る。選択型は選択肢を付けられる", async () => {
    const { routes } = settingsRoutes();
    const post = spy(routes, "POST", "/api/workspaces/{workspaceId}/properties");
    openSection("properties", routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: "プロパティを追加" }));
    const dialog = await screen.findByRole("dialog", { name: "プロパティを追加" });
    await u.type(within(dialog).getByRole("textbox", { name: "名前" }), "対象");
    await u.click(within(dialog).getByRole("combobox", { name: "型" }));
    expect((await screen.findAllByRole("option")).map((o) => o.textContent)).toEqual([
      "テキスト",
      "数値",
      "日付",
      "単一選択",
      "複数選択",
      "人",
      "URL",
      "チェックボックス",
    ]);
    await u.click(screen.getByRole("option", { name: "複数選択" }));
    await u.click(within(dialog).getByRole("button", { name: "選択肢を追加" }));
    await u.type(within(dialog).getByRole("textbox", { name: "選択肢 1 の名前" }), "画面");
    await u.click(within(dialog).getByRole("button", { name: "追加する" }));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect(bodyOf(post)).toEqual({
      name: "対象",
      type: "multi_select",
      options: [{ name: "画面", color: "#64748B" }],
    });
    expect(await screen.findByText("対象")).toBeTruthy();
  });

  it("名前だけ変えても、既存の選択肢(アーカイブ済みを含む)をすべて ID つきで送る", async () => {
    const { routes } = settingsRoutes();
    const patch = spy(routes, "PATCH", "/api/workspaces/{workspaceId}/properties/{propertyId}");
    openSection("properties", routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: `${priority.name} のメニュー` }));
    await u.click(await screen.findByRole("menuitem", { name: "編集" }));
    const dialog = await screen.findByRole("dialog", { name: `${priority.name} を編集` });
    const name = within(dialog).getByRole("textbox", { name: "名前" });
    await u.clear(name);
    await u.type(name, "重要度");
    await u.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(bodyOf(patch)).toEqual(propertyPatch(priority, { name: "重要度" }));
    expect(await screen.findByText("重要度")).toBeTruthy();
  });

  it("選択肢を足し・並べ替え・アーカイブして送る(消せない)", async () => {
    const { routes } = settingsRoutes();
    const patch = spy(routes, "PATCH", "/api/workspaces/{workspaceId}/properties/{propertyId}");
    openSection("properties", routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: `${priority.name} のメニュー` }));
    await u.click(await screen.findByRole("menuitem", { name: "編集" }));
    const dialog = await screen.findByRole("dialog", { name: `${priority.name} を編集` });
    // 既存の選択肢には「外す」が無く、アーカイブだけ
    expect(within(dialog).queryByRole("button", { name: "選択肢 1 を外す" })).toBeNull();
    await u.click(within(dialog).getByRole("button", { name: `${low.name} をアーカイブ` }));
    await u.click(within(dialog).getByRole("button", { name: `${held.name} を戻す` }));
    await u.click(within(dialog).getByRole("button", { name: "選択肢を追加" }));
    await u.type(within(dialog).getByRole("textbox", { name: "選択肢 5 の名前" }), "最優先");
    drop("option-list", "new-0", high.id);
    await u.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(bodyOf(patch)).toEqual({
      name: priority.name,
      archived: false,
      options: [
        { name: "最優先", color: "#4F46E5", archived: false },
        { id: high.id, name: high.name, color: high.color, archived: false },
        { id: middle.id, name: middle.name, color: middle.color, archived: false },
        { id: low.id, name: low.name, color: low.color, archived: true },
        { id: held.id, name: held.name, color: held.color, archived: false },
      ],
    });
  });

  it("定義のドロップで、アーカイブ済みを含むすべての ID を PUT /properties/order に送る", async () => {
    const { routes } = settingsRoutes();
    const put = spy(routes, "PUT", "/api/workspaces/{workspaceId}/properties/order");
    openSection("properties", routes);
    expect(await screen.findByRole("button", { name: `${estimate.name} を並べ替え` })).toBeTruthy();
    drop("property-list", estimate.id, priority.id);
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(bodyOf(put)).toEqual({ ids: [estimate.id, priority.id, oldCategory.id] });
  });

  it("定義をアーカイブし、アーカイブ済みを戻す", async () => {
    const { routes } = settingsRoutes();
    const patch = spy(routes, "PATCH", "/api/workspaces/{workspaceId}/properties/{propertyId}");
    openSection("properties", routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: `${estimate.name} のメニュー` }));
    await u.click(await screen.findByRole("menuitem", { name: "アーカイブ" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(bodyOf(patch)).toEqual({ name: estimate.name, archived: true });
    await u.click(screen.getByRole("button", { name: `${oldCategory.name} のメニュー` }));
    await u.click(await screen.findByRole("menuitem", { name: "アーカイブから戻す" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(2));
    expect(bodyOf(patch, 1)).toEqual({ name: oldCategory.name, archived: false });
  });

  it("admin でなければ見るだけ", async () => {
    const { routes } = settingsRoutes({ role: "member" });
    openSection("properties", routes);
    expect(await screen.findByText(priority.name)).toBeTruthy();
    expect(screen.queryAllByRole("button", { name: /プロパティを追加|のメニュー|を並べ替え/ })).toHaveLength(0);
  });
});

describe("カスタムプロパティ(プロジェクト専用。Ruling 29)", () => {
  it("プロジェクトの設定で専用の定義の名前と選択肢を変える(既存の選択肢の ID を含めて送る)", async () => {
    const routes = projectRoutes();
    const patch = spy(routes, "PATCH", "/api/workspaces/{workspaceId}/projects/{projectId}/properties/{propertyId}");
    setup(<ProjectSettingsTab workspaceId={ws} projectId={sampleProject.id} />, routes);
    const u = user();
    const [login] = sampleProjectOnlyProperty.options;
    await u.click(await screen.findByRole("button", { name: `${sampleProjectOnlyProperty.name} のメニュー` }));
    await u.click(await screen.findByRole("menuitem", { name: "編集" }));
    const dialog = await screen.findByRole("dialog", { name: `${sampleProjectOnlyProperty.name} を編集` });
    await u.click(within(dialog).getByRole("button", { name: "選択肢を追加" }));
    await u.type(within(dialog).getByRole("textbox", { name: "選択肢 2 の名前" }), "設定");
    await u.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(pathOf(patch)).toMatchObject({ projectId: sampleProject.id, propertyId: sampleProjectOnlyProperty.id });
    expect(bodyOf(patch)).toEqual({
      name: sampleProjectOnlyProperty.name,
      archived: false,
      options: [
        { id: login.id, name: login.name, color: login.color, archived: false },
        { name: "設定", color: "#94A3B8", archived: false },
      ],
    });
  });

  it("専用の定義のドロップで、専用の定義だけの ID を PUT .../properties/order に送る", async () => {
    const routes = projectRoutes();
    const second = { ...sampleProjectOnlyProperty, id: "00000000-0000-4000-8000-000000000d12", name: "端末", position: 1 };
    const listPath = "/api/workspaces/{workspaceId}/projects/{projectId}/properties";
    const list = routes.GET?.[listPath] as FakeRoute;
    routes.GET = {
      ...routes.GET,
      [listPath]: async (init) => {
        const { data } = (await list(init)) as { data: unknown[] };
        return { data: [...data, { property: second, selected: false }] };
      },
    };
    const put = spy(routes, "PUT", "/api/workspaces/{workspaceId}/projects/{projectId}/properties/order");
    setup(<PropertiesSection workspaceId={ws} projectId={sampleProject.id} canEdit />, routes);
    expect(await screen.findByRole("button", { name: `${second.name} を並べ替え` })).toBeTruthy();
    drop("property-list", second.id, sampleProjectOnlyProperty.id);
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(pathOf(put)).toMatchObject({ projectId: sampleProject.id });
    expect(bodyOf(put)).toEqual({ ids: [second.id, sampleProjectOnlyProperty.id] });
  });

  it("専用の定義をアーカイブする", async () => {
    const routes = projectRoutes();
    const patch = spy(routes, "PATCH", "/api/workspaces/{workspaceId}/projects/{projectId}/properties/{propertyId}");
    setup(<PropertiesSection workspaceId={ws} projectId={sampleProject.id} canEdit />, routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: `${sampleProjectOnlyProperty.name} のメニュー` }));
    await u.click(await screen.findByRole("menuitem", { name: "アーカイブ" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(bodyOf(patch)).toEqual(propertyPatch(sampleProjectOnlyProperty, { archived: true }));
  });
});
