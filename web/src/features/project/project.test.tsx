import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { clearNotice } from "../../app/notice";
import { failingRoute, fakeApi, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { projectRoutes } from "../../testing/projectRoutes";
import { shellRoutes } from "../../testing/shellRoutes";
import {
  sampleAgents,
  sampleMembers,
  sampleMilestones,
  sampleNamedServiceAccount,
  sampleProject,
  sampleProperties,
  sampleServiceAccount,
  sampleTeams,
  sampleWorkRepositories,
  sampleWorkspace,
} from "../../testing/samples";
import { CreateProjectDialog } from "./CreateProjectDialog";
import { MilestonesTab } from "./MilestonesTab";
import { OverviewTab } from "./OverviewTab";
import { ProjectLayout, ProjectStatusIcon, projectStatusLabels } from "./ProjectLayout";
import { ProjectListPage } from "./ProjectListPage";
import { ProjectSettingsTab } from "./ProjectSettingsTab";
import { milestonePatch, projectPatch } from "./useProject";

const ws = sampleWorkspace.id;
const pid = sampleProject.id;
const [hanako, ichiro, misaki] = sampleMembers;
const [frontend] = sampleTeams;
const [alpha, beta] = sampleMilestones;
const [priority, estimate] = sampleProperties;

type Params = { params: { path: Record<string, string> }; body?: unknown };

// 偽の API の受け口を vi.fn で包み、呼ばれた内容を確かめられるようにする
function spy(routes: FakeRoutes, method: keyof FakeRoutes, path: string) {
  const original = routes[method]?.[path] as FakeRoute;
  const fn = vi.fn(original);
  routes[method] = { ...routes[method], [path]: fn };
  return fn;
}

function setup(ui: ReactNode, routes: FakeRoutes = projectRoutes()) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  const { container } = render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        {ui}
      </AppContextProvider>
    </QueryClientProvider>,
  );
  return { client, container };
}

const user = () => userEvent.setup();

// GET の 1 つを失敗させる
function failing(path: string, routes: FakeRoutes = projectRoutes()): FakeRoutes {
  return { ...routes, GET: { ...routes.GET, [path]: failingRoute } };
}

const bodyOf = (fn: ReturnType<typeof vi.fn>, call = 0) => (fn.mock.calls[call][0] as Params).body;
const pathOf = (fn: ReturnType<typeof vi.fn>, call = 0) => (fn.mock.calls[call][0] as Params).params.path;

// Radix の Select は開くときに jsdom に無い関数を呼ぶ
beforeAll(() => {
  Element.prototype.scrollIntoView ??= () => {};
  Element.prototype.hasPointerCapture ??= () => false;
  Element.prototype.releasePointerCapture ??= () => {};
  // Radix の Switch(自動修正の設定)が要素の大きさの監視に使う
  globalThis.ResizeObserver ??= class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
});

afterEach(() => {
  cleanup();
  clearNotice();
});

describe("projectPatch・milestonePatch(全置換の本文)", () => {
  it("変えた項目の他は今の値を載せ、本文に無い項目(ID・参加者など)は載せない", () => {
    expect(projectPatch(sampleProject, { name: "新しい名前" })).toEqual({
      name: "新しい名前",
      description: sampleProject.description,
      startDate: sampleProject.startDate,
      endDate: sampleProject.endDate,
      status: sampleProject.status,
      visibility: sampleProject.visibility,
    });
    expect(milestonePatch(alpha, { dueDate: "2026-12-24" })).toEqual({
      name: alpha.name,
      description: alpha.description,
      startDate: alpha.startDate,
      dueDate: "2026-12-24",
      status: alpha.status,
    });
  });

  it("期間を消すときは項目を省く", () => {
    const body = projectPatch(sampleProject, { startDate: undefined });
    expect("startDate" in body).toBe(false);
    expect(body.endDate).toBe(sampleProject.endDate);
    expect("startDate" in milestonePatch(beta, {})).toBe(false);
  });
});

describe("CreateProjectDialog", () => {
  function open(routes = projectRoutes()) {
    const onCreated = vi.fn();
    const onOpenChange = vi.fn();
    const result = setup(
      <CreateProjectDialog workspaceId={ws} open onOpenChange={onOpenChange} onCreated={onCreated} />,
      routes,
    );
    return { ...result, onCreated, onOpenChange };
  }

  it("キー(英大文字にそろえる)・名前・公開範囲を送り、一覧を取り直してから作ったプロジェクトを渡す", async () => {
    const routes = projectRoutes();
    const post = spy(routes, "POST", "/api/workspaces/{workspaceId}/projects");
    const { client, onCreated } = open(routes);
    // 一覧のキャッシュ(サイドメニューが取ったもの)の代わり。見ている画面が無くても取り直す
    const list = vi.fn(() => []);
    await client.fetchQuery({ queryKey: ["projects", ws], queryFn: list });
    const u = user();
    await u.type(screen.getByRole("textbox", { name: "キー" }), "ops");
    expect((screen.getByRole("textbox", { name: "キー" }) as HTMLInputElement).value).toBe("OPS");
    await u.type(screen.getByRole("textbox", { name: "名前" }), "サーバー基盤");
    await u.click(screen.getByRole("radio", { name: "非公開" }));
    await u.click(screen.getByRole("button", { name: "作る" }));
    await waitFor(() => expect(onCreated).toHaveBeenCalledTimes(1));
    expect(bodyOf(post)).toEqual({ key: "OPS", name: "サーバー基盤", visibility: "private" });
    expect((onCreated.mock.calls[0][0] as { id: string }).id).toBe("new-project");
    expect(list).toHaveBeenCalledTimes(2);
  });

  it("サーバが 400 を返したら、直し方とサーバの文言を出す", async () => {
    const routes = projectRoutes();
    routes.POST = {
      ...routes.POST,
      "/api/workspaces/{workspaceId}/projects": () => {
        throw new ApiError(400, "validation", "validation: project key must match ^[A-Z][A-Z0-9]{1,9}$");
      },
    };
    open(routes);
    const u = user();
    await u.type(screen.getByRole("textbox", { name: "キー" }), "1A");
    await u.type(screen.getByRole("textbox", { name: "名前" }), "基盤");
    await u.click(screen.getByRole("button", { name: "作る" }));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("英大文字で始まる英大文字・数字 2〜10 文字");
    expect(alert.textContent).toContain("project key must match");
  });

  it("キーが使われていれば(409)別のキーにするよう伝える", async () => {
    const routes = projectRoutes();
    routes.POST = {
      ...routes.POST,
      "/api/workspaces/{workspaceId}/projects": () => {
        throw new ApiError(409, "conflict", "conflict: project key already exists");
      },
    };
    open(routes);
    const u = user();
    await u.type(screen.getByRole("textbox", { name: "キー" }), "WEB");
    await u.type(screen.getByRole("textbox", { name: "名前" }), "重複");
    await u.click(screen.getByRole("button", { name: "作る" }));
    expect((await screen.findByRole("alert")).textContent).toContain("このキーはすでに使われています");
  });
});

describe("ProjectListPage", () => {
  // ログイン中は sampleMembers[0]。ロールだけ変える。作成の POST は projectRoutes のもの
  function list(role: "admin" | "member" | "viewer") {
    const routes = shellRoutes({ role });
    routes.POST = { ...routes.POST, ...projectRoutes().POST };
    const onOpenProject = vi.fn();
    setup(<ProjectListPage workspaceId={ws} onOpenProject={onOpenProject} />, routes);
    return { onOpenProject };
  }

  it.each(["admin", "member"] as const)("%s は「新規プロジェクト」で作り、作ったプロジェクトを開く", async (role) => {
    const { onOpenProject } = list(role);
    const u = user();
    await u.click(await screen.findByRole("button", { name: "新規プロジェクト" }));
    const dialog = within(await screen.findByRole("dialog", { name: "プロジェクトを作る" }));
    await u.type(dialog.getByRole("textbox", { name: "キー" }), "OPS2");
    await u.type(dialog.getByRole("textbox", { name: "名前" }), "運用");
    await u.click(dialog.getByRole("button", { name: "作る" }));
    await waitFor(() => expect(onOpenProject).toHaveBeenCalledWith("new-project"));
  });

  it("行の名前の前にステータスのアイコンを出す", async () => {
    list("member");
    const link = await screen.findByRole("link", { name: new RegExp(sampleProject.name) });
    expect(within(link).getByRole("img", { name: projectStatusLabels[sampleProject.status] })).toBeTruthy();
  });

  // 一覧の API はアーカイブ済みも返す
  const archivedOne = { ...sampleProject, id: "p-arch", key: "OLD", name: "終わった案件", archived: true };
  function listWith(projects: (typeof sampleProject)[]) {
    const routes = shellRoutes();
    routes.GET = { ...routes.GET, "/api/workspaces/{workspaceId}/projects": () => ({ data: projects }) };
    const onOpenProject = vi.fn();
    setup(<ProjectListPage workspaceId={ws} onOpenProject={onOpenProject} />, routes);
    return { onOpenProject };
  }

  it("アーカイブ済みは通常の一覧に出さず、「アーカイブ済み(1)」を開くと出て、リンクで開ける", async () => {
    const { onOpenProject } = listWith([sampleProject, archivedOne]);
    expect(await screen.findByRole("link", { name: new RegExp(sampleProject.name) })).toBeTruthy();
    expect(screen.queryByRole("link", { name: /終わった案件/ })).toBeNull();
    const u = user();
    await u.click(screen.getByRole("button", { name: /アーカイブ済み\(1\)/ }));
    await u.click(await screen.findByRole("link", { name: /終わった案件/ }));
    expect(onOpenProject).toHaveBeenCalledWith("p-arch");
  });

  it("アーカイブ済みが 0 件なら「アーカイブ済み」のボタンを出さない", async () => {
    listWith([sampleProject]);
    expect(await screen.findByRole("link", { name: new RegExp(sampleProject.name) })).toBeTruthy();
    expect(screen.queryByRole("button", { name: /アーカイブ済み/ })).toBeNull();
  });

  it("全件アーカイブ済みなら、空の表示ではなく「アーカイブ済み(n)」を出す", async () => {
    listWith([archivedOne]);
    expect(await screen.findByRole("button", { name: /アーカイブ済み\(1\)/ })).toBeTruthy();
    expect(screen.queryByText("見られるプロジェクトはありません")).toBeNull();
  });

  describe("アーカイブ済みの一覧(archived)", () => {
    function listArchived(projects: (typeof sampleProject)[]) {
      const routes = shellRoutes();
      routes.GET = { ...routes.GET, "/api/workspaces/{workspaceId}/projects": () => ({ data: projects }) };
      const onOpenProject = vi.fn();
      setup(<ProjectListPage workspaceId={ws} archived onOpenProject={onOpenProject} />, routes);
      return { onOpenProject };
    }

    it("タイトルは「アーカイブ済みのプロジェクト」で、アーカイブ済みだけを並べ、リンクで開ける", async () => {
      const { onOpenProject } = listArchived([sampleProject, archivedOne]);
      expect(await screen.findByRole("heading", { name: "アーカイブ済みのプロジェクト" })).toBeTruthy();
      await user().click(await screen.findByRole("link", { name: /終わった案件/ }));
      expect(onOpenProject).toHaveBeenCalledWith("p-arch");
      expect(screen.queryByRole("link", { name: new RegExp(sampleProject.name) })).toBeNull();
      // 通常の一覧の畳み込みや作成の入口は出さない
      expect(screen.queryByRole("button", { name: /アーカイブ済み\(/ })).toBeNull();
      expect(screen.queryByRole("button", { name: "新規プロジェクト" })).toBeNull();
    });

    it("アーカイブ済みが無ければ空の表示を出す", async () => {
      listArchived([sampleProject]);
      expect(await screen.findByText("アーカイブ済みのプロジェクトはありません")).toBeTruthy();
      expect(screen.queryByRole("link", { name: new RegExp(sampleProject.name) })).toBeNull();
    });
  });

  it("viewer には「新規プロジェクト」を出さない", async () => {
    list("viewer");
    expect(await screen.findByRole("link", { name: /サーバー基盤/ })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "新規プロジェクト" })).toBeNull();
  });
});

describe("ProjectStatusIcon", () => {
  it.each([
    ["not_started", "text-ink-sub"],
    ["in_progress", "text-warning"],
    ["done", "text-success"],
    ["canceled", "text-ink-sub"],
  ] as const)("プロジェクトステータスのアイコンは状態ごとの色で出す(%s)", (status, color) => {
    render(<ProjectStatusIcon status={status} label />);
    expect(screen.getByRole("img", { name: projectStatusLabels[status] }).classList.contains(color)).toBe(true);
  });
});

describe("ProjectLayout", () => {
  it.each([
    ["owner", true],
    ["participant", false],
    ["viewer", false],
  ] as const)("設定のタブは myRole が %s なら出す: %s", async (myRole, shown) => {
    setup(
      <ProjectLayout workspaceId={ws} projectId={pid} tab="overview" onSelectTab={() => {}}>
        中身
      </ProjectLayout>,
      projectRoutes({ myRole }),
    );
    const tabs = await screen.findByRole("navigation", { name: "プロジェクトの画面" });
    expect(within(tabs).getByRole("link", { name: "概要" })).toBeTruthy();
    expect(within(tabs).queryByRole("link", { name: "設定" }) !== null).toBe(shown);
  });

  it("アーカイブ済みなら帯を出し、解除の操作はオーナーにだけ出す", async () => {
    const routes = projectRoutes({ myRole: "owner", project: { archived: true } });
    const post = spy(routes, "POST", "/api/workspaces/{workspaceId}/projects/{projectId}/unarchive");
    setup(
      <ProjectLayout workspaceId={ws} projectId={pid} tab="overview" onSelectTab={() => {}}>
        中身
      </ProjectLayout>,
      routes,
    );
    const banner = await screen.findByText("このプロジェクトはアーカイブされています");
    await user().click(within(banner.parentElement as HTMLElement).getByRole("button", { name: "解除" }));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect(pathOf(post)).toMatchObject({ projectId: pid });
  });

  it("アーカイブ済みでも参加者には解除の操作を出さない", async () => {
    setup(
      <ProjectLayout workspaceId={ws} projectId={pid} tab="overview" onSelectTab={() => {}}>
        中身
      </ProjectLayout>,
      projectRoutes({ myRole: "participant", project: { archived: true } }),
    );
    expect(await screen.findByText("このプロジェクトはアーカイブされています")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "解除" })).toBeNull();
  });

  it("アーカイブされていなければ帯を出さない", async () => {
    setup(
      <ProjectLayout workspaceId={ws} projectId={pid} tab="overview" onSelectTab={() => {}}>
        中身
      </ProjectLayout>,
      projectRoutes({ myRole: "owner" }),
    );
    await screen.findByRole("navigation", { name: "プロジェクトの画面" });
    expect(screen.queryByText("このプロジェクトはアーカイブされています")).toBeNull();
  });

  it("プロジェクトが見られなければ(404)そう伝える", async () => {
    setup(
      <ProjectLayout workspaceId={ws} projectId="00000000-0000-4000-8000-00000000ffff" tab="overview" onSelectTab={() => {}}>
        中身
      </ProjectLayout>,
    );
    expect(await screen.findByText("このプロジェクトは見られません")).toBeTruthy();
  });
});

describe("OverviewTab", () => {
  it("説明・ステータス・期間・オーナー・公開範囲を出す", async () => {
    setup(<OverviewTab workspaceId={ws} projectId={pid} />, projectRoutes({ myRole: "participant" }));
    expect(await screen.findByText(sampleProject.description)).toBeTruthy();
    const term = (name: string) =>
      screen.getAllByRole("term").find((el) => el.textContent === name)?.nextElementSibling?.textContent;
    await waitFor(() => expect(term("オーナー")).toBe(hanako.displayName));
    expect(term("ステータス")).toBe("In Progress");
    expect(term("期間")).toBe("2026/12/01 – 2027/01/31");
    expect(term("公開範囲")).toBe("公開");
    expect(screen.queryByRole("button", { name: /^ステータス:/ })).toBeNull();
    expect(screen.queryByLabelText("開始日")).toBeNull();
    expect(screen.queryByRole("button", { name: "説明を編集" })).toBeNull();
  });

  it.each([
    ["オーナー", "owner"],
    ["閲覧者", "participant"],
  ] as const)("概要は説明とプロパティを別の列に置く(%s)", async (_, myRole) => {
    const { container } = setup(<OverviewTab workspaceId={ws} projectId={pid} />, projectRoutes({ myRole }));
    const description = await screen.findByText(sampleProject.description);
    const props = (await screen.findAllByRole("term"))[0].closest("dl")!;
    const frame = container.firstElementChild!;
    const column = (el: Element) => [...frame.children].find((c) => c.contains(el));
    const left = column(description)!;
    const right = column(props)!;
    expect(left.parentElement).toBe(frame);
    expect(right.parentElement).toBe(frame);
    expect(left).not.toBe(right);
    expect(frame.className).toContain("min-[840px]:flex-row");
  });

  const patchPath = "/api/workspaces/{workspaceId}/projects/{projectId}";

  it("オーナーはステータスを選ぶと、他の項目を今の値のまま載せて送る", async () => {
    const routes = projectRoutes();
    const patch = spy(routes, "PATCH", patchPath);
    setup(<OverviewTab workspaceId={ws} projectId={pid} />, routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: "ステータス: In Progress" }));
    await u.click(await screen.findByRole("menuitemcheckbox", { name: "Done" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(bodyOf(patch)).toEqual(projectPatch(sampleProject, { status: "done" }));
  });

  it("オーナーが今と同じステータスを選んでも送らない", async () => {
    const routes = projectRoutes();
    const patch = spy(routes, "PATCH", patchPath);
    setup(<OverviewTab workspaceId={ws} projectId={pid} />, routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: "ステータス: In Progress" }));
    await u.click(await screen.findByRole("menuitemcheckbox", { name: "In Progress" }));
    expect(patch).not.toHaveBeenCalled();
  });

  it("オーナーは開始日・終了日を変えると送り、空にすると期間を消す", async () => {
    const routes = projectRoutes();
    const patch = spy(routes, "PATCH", patchPath);
    setup(<OverviewTab workspaceId={ws} projectId={pid} />, routes);
    const u = user();
    const start = await screen.findByLabelText("開始日");
    await u.clear(start);
    await u.type(start, "2026-12-05{Enter}");
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(bodyOf(patch, 0)).toEqual(projectPatch(sampleProject, { startDate: "2026-12-05" }));
    await u.clear(screen.getByLabelText("終了日"));
    await u.tab();
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(2));
    expect(bodyOf(patch, 1)).not.toHaveProperty("endDate");
  });

  it("オーナーは説明を編集して保存できる", async () => {
    const routes = projectRoutes();
    const patch = spy(routes, "PATCH", patchPath);
    // 保存後の取り直しが新しい説明を返すようにする(偽の GET は固定の値を返すため)
    const get = routes.GET?.[patchPath] as FakeRoute;
    routes.GET = {
      ...routes.GET,
      [patchPath]: async (init) => {
        const res = (await get(init)) as { data: object };
        return patch.mock.calls.length === 0 ? res : { data: { ...res.data, description: "新しい説明" } };
      },
    };
    setup(<OverviewTab workspaceId={ws} projectId={pid} />, routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: "説明を編集" }));
    const box = screen.getByRole("textbox", { name: "説明" });
    expect((box as HTMLTextAreaElement).value).toBe(sampleProject.description);
    await u.clear(box);
    await u.type(box, "新しい説明");
    await u.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(bodyOf(patch)).toEqual(projectPatch(sampleProject, { description: "新しい説明" }));
    await waitFor(() => expect(screen.queryByRole("textbox", { name: "説明" })).toBeNull());
    expect(await screen.findByText("新しい説明")).toBeTruthy();
  });

  it("説明の保存に失敗すると、入力を残したまま開いている", async () => {
    const routes = projectRoutes();
    routes.PATCH = { ...routes.PATCH, [patchPath]: failingRoute };
    setup(<OverviewTab workspaceId={ws} projectId={pid} />, routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: "説明を編集" }));
    const box = screen.getByRole("textbox", { name: "説明" });
    await u.clear(box);
    await u.type(box, "新しい説明");
    await u.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() =>
      expect((screen.getByRole("button", { name: "保存" }) as HTMLButtonElement).disabled).toBe(false),
    );
    expect((screen.getByRole("textbox", { name: "説明" }) as HTMLTextAreaElement).value).toBe("新しい説明");
  });

  it("保存の応答が届くまで、ステータスと期間は触れない", async () => {
    const routes = projectRoutes();
    let release: () => void = () => {};
    const original = routes.PATCH?.[patchPath] as FakeRoute;
    routes.PATCH = {
      ...routes.PATCH,
      [patchPath]: async (init) => {
        await new Promise<void>((resolve) => (release = resolve));
        return original(init);
      },
    };
    setup(<OverviewTab workspaceId={ws} projectId={pid} />, routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: "ステータス: In Progress" }));
    await u.click(await screen.findByRole("menuitemcheckbox", { name: "Done" }));
    await waitFor(() =>
      expect((screen.getByRole("button", { name: /^ステータス:/ }) as HTMLButtonElement).disabled).toBe(true),
    );
    expect((screen.getByLabelText("開始日") as HTMLInputElement).disabled).toBe(true);
    expect((screen.getByLabelText("終了日") as HTMLInputElement).disabled).toBe(true);
    release();
    await waitFor(() =>
      expect((screen.getByRole("button", { name: /^ステータス:/ }) as HTMLButtonElement).disabled).toBe(false),
    );
    expect((screen.getByLabelText("開始日") as HTMLInputElement).disabled).toBe(false);
  });

  it("説明を変えずに保存すると送らずに閉じる", async () => {
    const routes = projectRoutes();
    const patch = spy(routes, "PATCH", patchPath);
    setup(<OverviewTab workspaceId={ws} projectId={pid} />, routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: "説明を編集" }));
    await u.click(screen.getByRole("button", { name: "保存" }));
    expect(screen.queryByRole("textbox", { name: "説明" })).toBeNull();
    expect(patch).not.toHaveBeenCalled();
  });
});

describe("読み込みの失敗", () => {
  it("概要はメンバーを読み込めなければ、そう伝えて再試行できる", async () => {
    setup(<OverviewTab workspaceId={ws} projectId={pid} />, failing("/api/workspaces/{workspaceId}/members"));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("概要を読み込めませんでした");
    expect(within(alert).getByRole("button", { name: "再試行" })).toBeTruthy();
  });

  it("設定はメンバー・チームを読み込めなければ、そう伝えて再試行できる", async () => {
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, failing("/api/workspaces/{workspaceId}/teams"));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("設定を読み込めませんでした");
    expect(within(alert).getByRole("button", { name: "再試行" })).toBeTruthy();
  });

  it("設定のプロパティを読み込めなければ、その欄でそう伝える(他の欄は使える)", async () => {
    setup(
      <ProjectSettingsTab workspaceId={ws} projectId={pid} />,
      failing("/api/workspaces/{workspaceId}/projects/{projectId}/properties"),
    );
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("プロパティを読み込めませんでした");
    expect(screen.getByRole("textbox", { name: "名前" })).toBeTruthy();
  });
});

describe("MilestonesTab", () => {
  it("マイルストーンを並べ、参加者は作れる", async () => {
    const routes = projectRoutes({ myRole: "participant" });
    const post = spy(routes, "POST", "/api/workspaces/{workspaceId}/projects/{projectId}/milestones");
    setup(<MilestonesTab workspaceId={ws} projectId={pid} />, routes);
    expect(await screen.findByText(alpha.name)).toBeTruthy();
    expect(screen.getByText(beta.name)).toBeTruthy();
    const u = user();
    await u.click(screen.getByRole("button", { name: "マイルストーンを追加" }));
    const dialog = await screen.findByRole("dialog", { name: "マイルストーンを追加" });
    await u.type(within(dialog).getByRole("textbox", { name: "名前" }), "正式版");
    await u.type(within(dialog).getByLabelText("期限"), "2027-03-31");
    await u.click(within(dialog).getByRole("button", { name: "追加する" }));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect(bodyOf(post)).toEqual({ name: "正式版", description: "", dueDate: "2027-03-31" });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("名前と期限を変えると、他の項目を今の値のまま載せて送る", async () => {
    const routes = projectRoutes();
    const patch = spy(routes, "PATCH", "/api/workspaces/{workspaceId}/projects/{projectId}/milestones/{milestoneId}");
    setup(<MilestonesTab workspaceId={ws} projectId={pid} />, routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: `${alpha.name} を編集` }));
    const dialog = await screen.findByRole("dialog", { name: "マイルストーンを編集" });
    const name = within(dialog).getByRole("textbox", { name: "名前" });
    await u.clear(name);
    await u.type(name, "α 版(社内)");
    const due = within(dialog).getByLabelText("期限");
    await u.clear(due);
    await u.type(due, "2026-12-24");
    await u.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(pathOf(patch).milestoneId).toBe(alpha.id);
    expect(bodyOf(patch)).toEqual({
      name: "α 版(社内)",
      description: alpha.description,
      startDate: alpha.startDate,
      dueDate: "2026-12-24",
      status: alpha.status,
    });
  });

  it("確かめてから削除する(タスクが付いていても消せる)", async () => {
    const routes = projectRoutes();
    const del = spy(routes, "DELETE", "/api/workspaces/{workspaceId}/projects/{projectId}/milestones/{milestoneId}");
    setup(<MilestonesTab workspaceId={ws} projectId={pid} />, routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: `${alpha.name} を削除` }));
    const dialog = await screen.findByRole("dialog", { name: "マイルストーンを削除しますか" });
    expect(dialog.textContent).toContain("付いているタスクからは外れます");
    await u.click(within(dialog).getByRole("button", { name: "削除する" }));
    await waitFor(() => expect(del).toHaveBeenCalledTimes(1));
    expect(pathOf(del).milestoneId).toBe(alpha.id);
  });

  it("Viewer には作成・編集・削除を出さない", async () => {
    setup(<MilestonesTab workspaceId={ws} projectId={pid} />, projectRoutes({ myRole: "viewer" }));
    expect(await screen.findByText(alpha.name)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "マイルストーンを追加" })).toBeNull();
    expect(screen.queryByRole("button", { name: `${alpha.name} を編集` })).toBeNull();
    expect(screen.queryByRole("button", { name: `${alpha.name} を削除` })).toBeNull();
  });
});

describe("ProjectSettingsTab", () => {
  it("オーナーでなければ設定を出さない", async () => {
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, projectRoutes({ myRole: "participant" }));
    expect(await screen.findByText("プロジェクトの設定を変えられるのはオーナーだけです")).toBeTruthy();
    expect(screen.queryByRole("textbox", { name: "名前" })).toBeNull();
  });

  it("名前だけ直しても、説明・期間・ステータス・公開範囲を今の値のまま載せて送る", async () => {
    const routes = projectRoutes();
    const patch = spy(routes, "PATCH", "/api/workspaces/{workspaceId}/projects/{projectId}");
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, routes);
    const u = user();
    const name = await screen.findByRole("textbox", { name: "名前" });
    await u.clear(name);
    await u.type(name, "Web 画面");
    await u.click(screen.getByRole("button", { name: "変更を保存" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(bodyOf(patch)).toEqual({
      name: "Web 画面",
      description: sampleProject.description,
      startDate: sampleProject.startDate,
      endDate: sampleProject.endDate,
      status: sampleProject.status,
      visibility: sampleProject.visibility,
    });
  });

  it("公開のプロジェクトには参加者の欄を出さない", async () => {
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />);
    expect(await screen.findByRole("textbox", { name: "名前" })).toBeTruthy();
    expect(screen.queryByRole("heading", { name: "参加者" })).toBeNull();
  });

  it("非公開なら参加者(人・チーム)を足し、外せる。オーナーは外せない", async () => {
    const routes = projectRoutes({ project: { visibility: "private" } });
    const put = spy(routes, "PUT", "/api/workspaces/{workspaceId}/projects/{projectId}/participants/{kind}/{participantId}");
    const del = spy(routes, "DELETE", "/api/workspaces/{workspaceId}/projects/{projectId}/participants/{kind}/{participantId}");
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, routes);
    const section = await screen.findByRole("region", { name: "参加者" });
    expect(within(section).getByText(ichiro.displayName)).toBeTruthy();
    expect(within(section).queryByRole("button", { name: `${hanako.displayName} を外す` })).toBeNull();
    const u = user();
    await u.click(within(section).getByRole("button", { name: `${ichiro.displayName} を外す` }));
    await waitFor(() => expect(del).toHaveBeenCalledTimes(1));
    expect(pathOf(del)).toMatchObject({ kind: "user", participantId: ichiro.principal.id });

    await u.click(within(section).getByRole("button", { name: "参加者を追加" }));
    const picker = await screen.findByRole("dialog", { name: "参加者を追加" });
    // 参加済みの人は候補に出ない
    expect(within(picker).queryByRole("option", { name: hanako.displayName })).toBeNull();
    await u.click(within(picker).getByRole("option", { name: frontend.name }));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(pathOf(put)).toMatchObject({ kind: "team", participantId: frontend.id });
  });

  it("非公開なら参加者にエージェントを足せる。参加済みのエージェントは名前で出る", async () => {
    const [coder, reviewer] = sampleAgents;
    const routes = projectRoutes({
      project: { visibility: "private", participants: [...sampleProject.participants, { kind: "agent", id: reviewer.id }] },
      agents: sampleAgents,
    });
    const put = spy(routes, "PUT", "/api/workspaces/{workspaceId}/projects/{projectId}/participants/{kind}/{participantId}");
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, routes);
    const section = await screen.findByRole("region", { name: "参加者" });
    expect(within(section).getByText(reviewer.displayName)).toBeTruthy();
    const u = user();
    await u.click(within(section).getByRole("button", { name: "参加者を追加" }));
    const picker = await screen.findByRole("dialog", { name: "参加者を追加" });
    expect(within(picker).queryByRole("option", { name: reviewer.displayName })).toBeNull();
    await u.click(within(picker).getByRole("option", { name: coder.displayName }));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(pathOf(put)).toMatchObject({ kind: "agent", participantId: coder.id });
  });

  it("参加者のサービスアカウントは「サービスアカウント」の印で出して外させず、参加者の追加とオーナーの移譲の候補に出さない", async () => {
    const routes = projectRoutes({
      project: {
        visibility: "private",
        participants: [...sampleProject.participants, { kind: "user", id: sampleServiceAccount.principal.id }],
      },
      serviceAccount: sampleServiceAccount,
    });
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, routes);
    const section = await screen.findByRole("region", { name: "参加者" });
    const row = (await within(section).findByText(sampleServiceAccount.displayName)).closest("li")!;
    expect(within(row).getByText("サービスアカウント")).toBeTruthy();
    expect(within(row).queryByRole("button")).toBeNull();

    const u = user();
    await u.click(within(section).getByRole("button", { name: "参加者を追加" }));
    let picker = await screen.findByRole("dialog", { name: "参加者を追加" });
    expect(within(picker).queryByRole("option", { name: sampleServiceAccount.displayName })).toBeNull();
    await u.keyboard("{Escape}");

    const owner = screen.getByRole("region", { name: "オーナー" });
    await u.click(within(owner).getByRole("button", { name: "オーナーを移す" }));
    picker = await screen.findByRole("dialog", { name: "オーナーを移す" });
    expect(within(picker).getByRole("option", { name: ichiro.displayName })).toBeTruthy();
    expect(within(picker).queryByRole("option", { name: sampleServiceAccount.displayName })).toBeNull();
  });

  it("管理者が作ったサービスアカウントは参加者の候補に出る。オーナーの候補には出ない", async () => {
    const routes = projectRoutes({ project: { visibility: "private" }, serviceAccount: sampleNamedServiceAccount });
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, routes);
    const section = await screen.findByRole("region", { name: "参加者" });
    const u = user();
    await u.click(within(section).getByRole("button", { name: "参加者を追加" }));
    let picker = await screen.findByRole("dialog", { name: "参加者を追加" });
    expect(within(picker).getByRole("option", { name: sampleNamedServiceAccount.displayName })).toBeTruthy();
    await u.keyboard("{Escape}");

    const owner = screen.getByRole("region", { name: "オーナー" });
    await u.click(within(owner).getByRole("button", { name: "オーナーを移す" }));
    picker = await screen.findByRole("dialog", { name: "オーナーを移す" });
    expect(within(picker).queryByRole("option", { name: sampleNamedServiceAccount.displayName })).toBeNull();
  });

  it("参加しているサービスアカウントには印と外すボタンを出す", async () => {
    const routes = projectRoutes({
      project: {
        visibility: "private",
        participants: [...sampleProject.participants, sampleNamedServiceAccount.principal],
      },
      serviceAccount: sampleNamedServiceAccount,
    });
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, routes);
    const section = await screen.findByRole("region", { name: "参加者" });
    const row = (await within(section).findByText(sampleNamedServiceAccount.displayName)).closest("li")!;
    expect(within(row).getByText("サービスアカウント")).toBeTruthy();
    expect(within(row).getByRole("button", { name: `${sampleNamedServiceAccount.displayName} を外す` })).toBeTruthy();
  });

  it("作業するリポジトリを候補から選び、説明を入れて登録できる(イメージは空なら既定)", async () => {
    const routes = projectRoutes();
    const post = spy(routes, "POST", "/api/workspaces/{workspaceId}/projects/{projectId}/work-repositories");
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, routes);
    const section = await screen.findByRole("region", { name: "作業するリポジトリ" });
    const u = user();
    await u.click(within(section).getByRole("button", { name: "リポジトリを追加" }));
    const picker = await screen.findByRole("dialog", { name: "リポジトリを追加" });
    await u.click(await within(picker).findByRole("option", { name: "your-org/docs" }));
    const dialog = await screen.findByRole("dialog", { name: "リポジトリを登録" });
    expect(dialog.textContent).toContain("your-org/docs");
    const submit = within(dialog).getByRole("button", { name: "登録する" }) as HTMLButtonElement;
    expect(submit.disabled).toBe(true);
    await u.type(within(dialog).getByRole("textbox", { name: "説明" }), "ドキュメント");
    await u.click(submit);
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect(bodyOf(post)).toEqual({ fullName: "your-org/docs", description: "ドキュメント", sandboxImage: "" });
    expect(await within(section).findByText("your-org/docs")).toBeTruthy();
  });

  it("登録済みのリポジトリを一覧に出し(イメージが空なら既定)、候補には出さない", async () => {
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, projectRoutes({ workRepositories: sampleWorkRepositories }));
    const section = await screen.findByRole("region", { name: "作業するリポジトリ" });
    const list = await within(section).findByRole("list", { name: "作業するリポジトリの一覧" });
    expect(within(list).getByText("your-org/web")).toBeTruthy();
    expect(within(list).getByText("既定")).toBeTruthy();
    expect(within(list).getByText("example.com/sandbox/go:1.25")).toBeTruthy();
    const u = user();
    await u.click(within(section).getByRole("button", { name: "リポジトリを追加" }));
    const picker = await screen.findByRole("dialog", { name: "リポジトリを追加" });
    await within(picker).findByRole("option", { name: "your-org/docs" });
    expect(within(picker).queryByRole("option", { name: "your-org/web" })).toBeNull();
  });

  it("候補が無ければ、GitHub App が入っているリポジトリが無いと伝える", async () => {
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, projectRoutes({ githubRepositories: [] }));
    const section = await screen.findByRole("region", { name: "作業するリポジトリ" });
    await user().click(within(section).getByRole("button", { name: "リポジトリを追加" }));
    const picker = await screen.findByRole("dialog", { name: "リポジトリを追加" });
    expect(await within(picker).findByText("GitHub App が入っているリポジトリがありません")).toBeTruthy();
  });

  it("作業するリポジトリの説明とイメージを変えられる", async () => {
    const [web] = sampleWorkRepositories;
    const routes = projectRoutes({ workRepositories: sampleWorkRepositories });
    const patch = spy(routes, "PATCH", "/api/workspaces/{workspaceId}/projects/{projectId}/work-repositories/{repositoryId}");
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: `${web.fullName} を編集` }));
    const dialog = await screen.findByRole("dialog", { name: "リポジトリを編集" });
    const description = within(dialog).getByRole("textbox", { name: "説明" });
    await u.clear(description);
    await u.type(description, "画面と文言");
    await u.type(within(dialog).getByRole("textbox", { name: "イメージ" }), "example.com/sandbox/node:22");
    await u.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(pathOf(patch).repositoryId).toBe(web.id);
    expect(bodyOf(patch)).toEqual({ description: "画面と文言", sandboxImage: "example.com/sandbox/node:22" });
  });

  it("ワークスペースの member には、イメージの欄が読み取りだけになり、保存でイメージを送らない", async () => {
    const [web] = sampleWorkRepositories;
    const base = projectRoutes({ workRepositories: sampleWorkRepositories });
    const routes: FakeRoutes = {
      ...base,
      GET: {
        ...base.GET,
        "/api/workspaces/{workspaceId}/members": () => ({
          data: sampleMembers.map((m, i) => (i === 0 ? { ...m, role: "member" as const } : m)),
        }),
      },
    };
    const patch = spy(routes, "PATCH", "/api/workspaces/{workspaceId}/projects/{projectId}/work-repositories/{repositoryId}");
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: `${web.fullName} を編集` }));
    const dialog = await screen.findByRole("dialog", { name: "リポジトリを編集" });
    const image = within(dialog).getByRole("textbox", { name: "イメージ" }) as HTMLInputElement;
    expect(image.readOnly).toBe(true);
    expect(dialog.textContent).toContain("イメージを変えられるのはワークスペースの管理者だけです");
    const description = within(dialog).getByRole("textbox", { name: "説明" });
    await u.clear(description);
    await u.type(description, "画面と文言");
    await u.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect(bodyOf(patch)).toEqual({ description: "画面と文言" });
  });

  it("作業するリポジトリを一覧から外せる", async () => {
    const [web] = sampleWorkRepositories;
    const routes = projectRoutes({ workRepositories: sampleWorkRepositories });
    const del = spy(routes, "DELETE", "/api/workspaces/{workspaceId}/projects/{projectId}/work-repositories/{repositoryId}");
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, routes);
    const u = user();
    await u.click(await screen.findByRole("button", { name: `${web.fullName} を外す` }));
    await waitFor(() => expect(del).toHaveBeenCalledTimes(1));
    expect(pathOf(del).repositoryId).toBe(web.id);
    // 自動修正の欄の選択肢にもリポジトリの名前があるので、一覧の中で確かめる
    const list = screen.getByRole("list", { name: "作業するリポジトリの一覧" });
    await waitFor(() => expect(within(list).queryByText(web.fullName)).toBeNull());
  });

  it("アーカイブは確かめてから行う(キャンセルなら何もしない)", async () => {
    const routes = projectRoutes();
    const post = spy(routes, "POST", "/api/workspaces/{workspaceId}/projects/{projectId}/archive");
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, routes);
    const section = await screen.findByRole("region", { name: "アーカイブ" });
    const u = user();
    await u.click(within(section).getByRole("button", { name: "アーカイブする" }));
    const cancel = await screen.findByRole("dialog", { name: "プロジェクトをアーカイブしますか" });
    await u.click(within(cancel).getByRole("button", { name: "キャンセル" }));
    expect(post).not.toHaveBeenCalled();

    await u.click(within(section).getByRole("button", { name: "アーカイブする" }));
    const confirm = await screen.findByRole("dialog", { name: "プロジェクトをアーカイブしますか" });
    await u.click(within(confirm).getByRole("button", { name: "アーカイブする" }));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect(pathOf(post)).toMatchObject({ projectId: pid });
  });

  it.each([
    ["アーカイブ", false, "アーカイブする"],
    ["解除", true, "アーカイブを解除"],
  ] as const)("%s が成功したらマイタスクも取り直す", async (_label, archived, button) => {
    const routes = projectRoutes({ project: { archived } });
    const { client } = setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, routes);
    const invalidate = vi.spyOn(client, "invalidateQueries");
    const section = await screen.findByRole("region", { name: "アーカイブ" });
    const u = user();
    await u.click(within(section).getByRole("button", { name: button }));
    if (!archived) {
      const confirm = await screen.findByRole("dialog", { name: "プロジェクトをアーカイブしますか" });
      await u.click(within(confirm).getByRole("button", { name: "アーカイブする" }));
    }
    await waitFor(() => expect(invalidate).toHaveBeenCalledWith({ queryKey: ["my-tasks", ws] }));
  });

  it("アーカイブ済みなら確認なしで解除する", async () => {
    const routes = projectRoutes({ project: { archived: true } });
    const post = spy(routes, "POST", "/api/workspaces/{workspaceId}/projects/{projectId}/unarchive");
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, routes);
    const section = await screen.findByRole("region", { name: "アーカイブ" });
    expect(within(section).queryByRole("button", { name: "アーカイブする" })).toBeNull();
    await user().click(within(section).getByRole("button", { name: "アーカイブを解除" }));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
  });

  it("オーナーを確かめてから移す(Viewer は候補に出ない)", async () => {
    const routes = projectRoutes();
    const put = spy(routes, "PUT", "/api/workspaces/{workspaceId}/projects/{projectId}/owner");
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, routes);
    const section = await screen.findByRole("region", { name: "オーナー" });
    const u = user();
    await u.click(within(section).getByRole("button", { name: "オーナーを移す" }));
    const picker = await screen.findByRole("dialog", { name: "オーナーを移す" });
    expect(within(picker).queryByRole("option", { name: misaki.displayName })).toBeNull();
    await u.click(within(picker).getByRole("option", { name: ichiro.displayName }));
    const confirm = await screen.findByRole("dialog", { name: "オーナーを移しますか" });
    await u.click(within(confirm).getByRole("button", { name: "移す" }));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(bodyOf(put)).toEqual({ userId: ichiro.principal.id });
  });

  it("ワークスペースの定義のチェックで使うプロパティを選ぶ(アーカイブした定義は出さない)", async () => {
    const routes = projectRoutes();
    const put = spy(routes, "PUT", "/api/workspaces/{workspaceId}/projects/{projectId}/properties/selection");
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, routes);
    const box = await screen.findByRole("checkbox", { name: priority.name });
    expect(box.getAttribute("aria-checked")).toBe("true");
    expect(screen.queryByRole("checkbox", { name: "旧カテゴリ" })).toBeNull();
    await user().click(box);
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(bodyOf(put)).toEqual({ ids: [estimate.id] });
    // 返った一覧(共通と専用)で置き換える。専用の定義は 1 つのまま
    await waitFor(() => expect(box.getAttribute("aria-checked")).toBe("false"));
    expect(screen.getAllByText("対象の画面")).toHaveLength(1);
  });

  it("プロジェクト専用のプロパティを作る(選択肢と色を付けられる)", async () => {
    const routes = projectRoutes();
    const post = spy(routes, "POST", "/api/workspaces/{workspaceId}/projects/{projectId}/properties");
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, routes);
    expect(await screen.findByText("対象の画面")).toBeTruthy();
    const u = user();
    await u.click(screen.getByRole("button", { name: "専用のプロパティを追加" }));
    const dialog = await screen.findByRole("dialog", { name: "専用のプロパティを追加" });
    await u.type(within(dialog).getByRole("textbox", { name: "名前" }), "リリース先");
    await u.click(within(dialog).getByRole("combobox", { name: "型" }));
    await u.click(await screen.findByRole("option", { name: "単一選択" }));
    await u.click(within(dialog).getByRole("button", { name: "選択肢を追加" }));
    await u.type(within(dialog).getByRole("textbox", { name: "選択肢 1 の名前" }), "本番");
    await u.click(within(dialog).getByRole("radio", { name: "赤" }));
    await u.click(within(dialog).getByRole("button", { name: "追加する" }));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect(bodyOf(post)).toEqual({
      name: "リリース先",
      type: "single_select",
      options: [{ name: "本番", color: "#DC2626" }],
    });
  });
});
