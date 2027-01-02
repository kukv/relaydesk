import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { clearNotice, useNotice } from "../../app/notice";
import { failingRoute, fakeApi, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { samplePullRequests } from "../../testing/githubRoutes";
import { mockMatchMedia } from "../../testing/matchMedia";
import {
  sampleActivities,
  sampleAgentRuns,
  sampleComments,
  sampleMembers,
  sampleProject,
  sampleProjectRules,
  sampleProperties,
  sampleServiceAccounts,
  sampleStatuses,
  sampleTasks,
  sampleWorkspace,
} from "../../testing/samples";
import { taskRoutes } from "../../testing/taskRoutes";
import { TaskPage } from "./TaskPage";

const ws = sampleWorkspace.id;
const [, task2, task3, task4, task5] = sampleTasks;
const [priority] = sampleProperties;
const [high, , low, onHold] = priority.options;
const projectTasksHref = `/w/${ws}/projects/${sampleProject.id}/tasks`;

type Params = { params: { path: Record<string, string> }; body?: unknown };

// 偽の API の受け口を vi.fn で包み、呼ばれた内容を確かめられるようにする
function spy(routes: FakeRoutes, method: keyof FakeRoutes, path: string) {
  const original = routes[method]?.[path] as FakeRoute;
  const fn = vi.fn(original);
  routes[method] = { ...routes[method], [path]: fn };
  return fn;
}

function NoticeText() {
  return <p data-testid="notice">{useNotice()?.message}</p>;
}

function setup(opts: { taskKey?: string; server?: ReturnType<typeof taskRoutes>; compact?: boolean } = {}) {
  const server = opts.server ?? taskRoutes();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  const onNavigate = vi.fn();
  const onKeyChange = vi.fn();
  const api = fakeApi(server.routes);
  const page = (taskKey: string) => (
    <QueryClientProvider client={client}>
      <AppContextProvider api={api} auth={auth}>
        <TaskPage
          workspaceId={ws}
          taskKey={taskKey}
          onNavigate={onNavigate}
          onKeyChange={onKeyChange}
          compact={opts.compact}
        />
        <NoticeText />
      </AppContextProvider>
    </QueryClientProvider>
  );
  const { rerender } = render(page(opts.taskKey ?? task2.key));
  // 経路の param だけが変わる(TanStack Router は画面を作り直さない)
  const changeKey = (taskKey: string) => rerender(page(taskKey));
  // SSE の task.changed / task.removed と同じ無効化
  const refetchTask = (id = task2.id) =>
    act(() => client.invalidateQueries({ queryKey: ["task", ws, id] }));
  return { server, client, onNavigate, onKeyChange, refetchTask, changeKey };
}

const user = () => userEvent.setup();

async function loaded(title = task2.title) {
  return screen.findByRole("heading", { level: 1, name: title });
}

const relationsPath = "/api/workspaces/{workspaceId}/tasks/{taskId}/relations";
const pullRequestsPath = "/api/workspaces/{workspaceId}/tasks/{taskId}/pull-requests";

// 「その他の操作」から項目を選ぶ(sub は 2 段目)
async function openAction(label: string, sub?: string) {
  await user().click(screen.getByRole("button", { name: "その他の操作" }));
  await user().click(await screen.findByRole("menuitem", { name: label }));
  if (sub !== undefined) await user().click(await screen.findByRole("menuitem", { name: sub }));
}

async function unlink(section: HTMLElement, key: string) {
  await user().click(await within(section).findByRole("button", { name: `${key} のメニュー` }));
  await user().click(await screen.findByRole("menuitem", { name: "外す" }));
}

// プロパティの欄の dt の隣の dd の文字
function valueOf(term: string): string {
  const dt = screen.getAllByRole("term").find((el) => el.textContent === term);
  if (dt === undefined) throw new Error(`term ${term} not found`);
  return dt.nextElementSibling?.textContent ?? "";
}

// 期限(2026-12-20)の表示は今日の年で変わるので、今日を止める
beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(new Date(2026, 11, 12, 9, 0));
});

afterEach(() => {
  vi.useRealTimers();
  cleanup();
  clearNotice();
  mockMatchMedia(false);
});

describe("TaskPage の並び", () => {
  it("タイトル → 本文 → 子タスク → プルリクエスト → 関連 → アクティビティ → コメント入力 の順に並ぶ", async () => {
    setup({
      server: taskRoutes({
        pullRequests: samplePullRequests,
        relations: [{ id: "r1", kind: "related", direction: "outgoing", taskId: task4.id }],
      }),
    });
    const order = [
      await loaded(),
      screen.getByRole("region", { name: "本文" }),
      screen.getByRole("heading", { name: "子タスク" }),
      await screen.findByRole("heading", { name: "プルリクエスト" }),
      await screen.findByRole("heading", { name: "関連" }),
      screen.getByRole("heading", { name: "アクティビティ" }),
      screen.getByRole("region", { name: "コメント入力" }),
    ];
    for (let i = 1; i < order.length; i++) {
      expect(order[i - 1].compareDocumentPosition(order[i]) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    }
  });

  it("スマホではプロパティを本文の直後(添付・子タスクの前)に置く", async () => {
    mockMatchMedia(true);
    setup();
    const order = [
      await loaded(),
      screen.getByRole("region", { name: "本文" }),
      screen.getByRole("complementary", { name: "プロパティ" }),
      await screen.findByRole("heading", { name: "添付" }),
      screen.getByRole("heading", { name: "子タスク" }),
      screen.getByRole("heading", { name: "アクティビティ" }),
      screen.getByRole("region", { name: "コメント入力" }),
    ];
    for (let i = 1; i < order.length; i++) {
      expect(order[i - 1].compareDocumentPosition(order[i]) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    }
    expect(screen.getAllByRole("complementary", { name: "プロパティ" })).toHaveLength(1);
  });

  it("右の欄は「プロパティ」1 つで、作成者・作成日時・最終更新日・最終更新者を別の行に出す", async () => {
    setup();
    await loaded();
    const aside = screen.getByRole("complementary", { name: "プロパティ" });
    expect(within(aside).getAllByRole("heading").map((h) => h.textContent)).toEqual(["プロパティ"]);
    await waitFor(() => expect(valueOf("最終更新者")).toBe("鈴木 一郎"));
    expect(valueOf("作成者")).toBe("佐藤 花子");
    expect(valueOf("作成日時")).toMatch(/^2026\/12\/01 \d\d:\d\d$/);
    expect(valueOf("最終更新日")).toMatch(/^2026\/12\/1[01] \d\d:\d\d$/);
    // 「更新」でなく「最終更新」
    expect(screen.queryByText("更新")).toBeNull();
    expect(screen.queryByRole("heading", { name: "更新" })).toBeNull();
  });

  it("削除したサービスアカウントの名前を作成者・コメント・アクティビティに出し、担当者の候補には出さない", async () => {
    const [, removed] = sampleServiceAccounts;
    const principal = { kind: "user" as const, id: removed.id };
    setup({
      server: taskRoutes({
        tasks: sampleTasks.map((t) => (t.id === task2.id ? { ...t, createdBy: principal } : t)),
        comments: [{ ...sampleComments[0], author: principal }, sampleComments[1]],
        activities: [{ ...sampleActivities[0], actor: { kind: "user", principal } }],
        serviceAccounts: sampleServiceAccounts,
      }),
    });
    await loaded();
    expect(valueOf("作成者")).toBe(removed.name);
    expect(valueOf("最終更新者")).toBe(removed.name);
    expect(await screen.findByRole("list", { name: `${removed.name} のコメントへの返信` })).toBeTruthy();
    expect(screen.queryByText(/不明なメンバー/)).toBeNull();
    await user().click(screen.getByRole("button", { name: /^担当者: / }));
    const picker = await screen.findByRole("dialog", { name: "担当者" });
    expect(within(picker).getByRole("option", { name: sampleMembers[1].displayName })).toBeTruthy();
    expect(within(picker).queryByRole("option", { name: removed.name })).toBeNull();
  });

  it("サービスアカウントの一覧だけが取れなくても、タスクは開ける", async () => {
    const server = taskRoutes();
    server.routes.GET!["/api/workspaces/{workspaceId}/service-accounts"] = failingRoute;
    setup({ server });
    await loaded();
    expect(valueOf("作成者")).toBe("佐藤 花子");
  });

  it("アクティビティが無ければ最終更新者は作成者", async () => {
    setup({ server: taskRoutes({ activities: [] }) });
    await loaded();
    await waitFor(() => expect(valueOf("最終更新者")).toBe("佐藤 花子"));
  });

  it("行為者がプロジェクトのルールなら、履歴の行と最終更新者にルールの名前を出す", async () => {
    const [rule] = sampleProjectRules;
    const byRule = { ...sampleActivities[2], id: "by-rule", actor: { kind: "rule" as const, ruleId: rule.id }, at: "2026-12-12T09:00:00Z" };
    setup({ server: taskRoutes({ activities: [...sampleActivities, byRule] }) });
    await loaded();
    expect(await screen.findByText(new RegExp(`^ルール「${rule.name}」 が `))).toBeTruthy();
    expect(valueOf("最終更新者")).toBe(`ルール「${rule.name}」`);
  });

  it("アーカイブした定義・プロジェクトで選んでいない定義は出さない", async () => {
    setup();
    await loaded();
    expect(screen.getAllByRole("term").map((t) => t.textContent)).toContain("優先度");
    expect(screen.queryByText("旧カテゴリ")).toBeNull();
  });
});

describe("TaskPage の取り込み元の Issue", () => {
  it("issue を持つタスクには、Issue へのリンクと注意の一文を出す", async () => {
    const issue = { repositoryFullName: "your-org/web", number: 12, url: "https://github.com/your-org/web/issues/12" };
    setup({ server: taskRoutes({ tasks: sampleTasks.map((t) => (t.id === task2.id ? { ...t, issue } : t)) }) });
    await loaded();
    const link = screen.getByRole("link", { name: "your-org/web#12" });
    expect(link.getAttribute("href")).toBe(issue.url);
    expect(link.getAttribute("target")).toBe("_blank");
    expect(
      screen.getByText(/GitHub の Issue から取り込んだタスクです。本文は外部の人が書いた文なので、読んでからエージェントをメンションしてください/),
    ).toBeTruthy();
  });

  it("issue を持たないタスクには出さない", async () => {
    setup();
    await loaded();
    expect(screen.queryByText(/GitHub の Issue から取り込んだタスクです/)).toBeNull();
  });
});

describe("TaskPage の編集", () => {
  it("タイトルを直して Enter で PATCH { title }。IME の変換中の Enter では送らない", async () => {
    const server = taskRoutes();
    const patch = spy(server.routes, "PATCH", "/api/workspaces/{workspaceId}/tasks/{taskId}");
    setup({ server });
    await loaded();
    await user().click(screen.getByRole("button", { name: "タイトルを編集" }));
    const input = screen.getByRole("textbox", { name: "タイトル" });
    await user().clear(input);
    await user().type(input, "一覧の画面を作る");
    fireEvent.keyDown(input, { key: "Enter", isComposing: true });
    fireEvent.keyDown(input, { key: "Enter", keyCode: 229 });
    expect(patch).not.toHaveBeenCalled();
    fireEvent.keyDown(input, { key: "Enter" });
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect((patch.mock.calls[0][0] as Params).body).toEqual({ title: "一覧の画面を作る" });
    expect(await loaded("一覧の画面を作る")).toBeTruthy();
  });

  it("タイトルの保存に失敗したら、打った題名を入力欄に残す", async () => {
    const server = taskRoutes();
    server.routes.PATCH!["/api/workspaces/{workspaceId}/tasks/{taskId}"] = () => {
      throw new ApiError(500, "internal", "boom");
    };
    const { client } = setup({ server });
    await loaded();
    await user().click(screen.getByRole("button", { name: "タイトルを編集" }));
    const input = screen.getByRole("textbox", { name: "タイトル" });
    await user().clear(input);
    await user().type(input, "保存できない題");
    fireEvent.keyDown(input, { key: "Enter" });
    await waitFor(() =>
      expect(client.getMutationCache().getAll().map((m) => m.state.status)).toEqual(["error"]),
    );
    expect((screen.getByRole("textbox", { name: "タイトル" }) as HTMLInputElement).value).toBe("保存できない題");
  });

  it("本文の編集中に同じタスクの取り直しが来ても、入力中の文字は残る", async () => {
    const server = taskRoutes();
    const patch = spy(server.routes, "PATCH", "/api/workspaces/{workspaceId}/tasks/{taskId}");
    const { refetchTask } = setup({ server });
    await loaded();
    await user().click(screen.getByRole("button", { name: "本文を編集" }));
    const area = screen.getByRole("textbox", { name: "本文" });
    await user().type(area, "下書きの文");

    // 他の人が本文とタイトルを変えた(task.changed で取り直す)
    server.state.tasks = server.state.tasks.map((t) =>
      t.id === task2.id ? { ...t, title: "他の人が直した題", body: "他の人の本文" } : t,
    );
    await refetchTask();
    expect(await loaded("他の人が直した題")).toBeTruthy();
    expect((screen.getByRole("textbox", { name: "本文" }) as HTMLTextAreaElement).value).toBe("下書きの文");

    await user().click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect((patch.mock.calls[0][0] as Params).body).toEqual({ body: "下書きの文" });
    expect(await screen.findByText("下書きの文")).toBeTruthy();
  });

  it("本文の編集で @ から候補を選ぶと名前で見え、保存ではトークンを送る", async () => {
    const server = taskRoutes();
    const patch = spy(server.routes, "PATCH", "/api/workspaces/{workspaceId}/tasks/{taskId}");
    setup({ server });
    await loaded();
    await user().click(screen.getByRole("button", { name: "本文を編集" }));
    const area = screen.getByRole("textbox", { name: "本文" }) as HTMLTextAreaElement;
    // 初めの本文を名前に直し終えるまでは書き込めない
    await waitFor(() => expect(area.readOnly).toBe(false));
    await user().clear(area);
    await user().type(area, "確認 @");
    await user().click(await screen.findByRole("option", { name: new RegExp(sampleMembers[0].displayName) }));
    expect(area.value).toBe(`確認 @${sampleMembers[0].displayName} `);
    await user().click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect((patch.mock.calls[0][0] as Params).body).toEqual({
      body: `確認 <@user:${sampleMembers[0].principal.id}> `,
    });
  });

  it("本文のトークンは編集中は名前で見え、変えずに保存すると送らずに閉じる", async () => {
    const body = `<@user:${sampleMembers[0].principal.id}> に確認`;
    const server = taskRoutes({ tasks: sampleTasks.map((t) => (t.id === task2.id ? { ...t, body } : t)) });
    const patch = spy(server.routes, "PATCH", "/api/workspaces/{workspaceId}/tasks/{taskId}");
    setup({ server });
    await loaded();
    await user().click(screen.getByRole("button", { name: "本文を編集" }));
    const area = screen.getByRole("textbox", { name: "本文" }) as HTMLTextAreaElement;
    await waitFor(() => expect(area.value).toBe(`@${sampleMembers[0].displayName} に確認`));
    await user().click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(screen.queryByRole("textbox", { name: "本文" })).toBeNull());
    expect(patch).not.toHaveBeenCalled();
  });

  it("前の値がある定義の取り直しに失敗しても、詳細を失敗の画面に替えず入力中の文字を残す", async () => {
    const server = taskRoutes();
    const path = "/api/workspaces/{workspaceId}/statuses";
    const original = server.routes.GET![path] as FakeRoute;
    let fail = false;
    server.routes.GET![path] = (init) => (fail ? Promise.reject(new Error("network")) : original(init));
    const { client } = setup({ server });
    await loaded();
    await user().click(screen.getByRole("button", { name: "本文を編集" }));
    await user().type(screen.getByRole("textbox", { name: "本文" }), "消えない下書き");
    fail = true;
    await act(() => client.refetchQueries({ queryKey: ["statuses", ws] }));
    await waitFor(() => expect(client.getQueryState(["statuses", ws])?.status).toBe("error"));
    expect(screen.queryByText("タスクを読み込めませんでした")).toBeNull();
    expect((screen.getByRole("textbox", { name: "本文" }) as HTMLTextAreaElement).value).toBe("消えない下書き");
  });

  it("編集中にタスクが別のプロジェクトへ移っても、入力中の文字は残る", async () => {
    const { server, refetchTask } = setup();
    await loaded();
    await user().click(screen.getByRole("button", { name: "本文を編集" }));
    await user().type(screen.getByRole("textbox", { name: "本文" }), "移る前の下書き");
    server.state.tasks = server.state.tasks.map((t) =>
      t.id === task2.id ? { ...t, key: "APP-7", projectId: server.otherProject.id } : t,
    );
    await refetchTask();
    await waitFor(() => expect(screen.getByText("APP-7")).toBeTruthy());
    expect((screen.getByRole("textbox", { name: "本文" }) as HTMLTextAreaElement).value).toBe("移る前の下書き");
  });

  it("本文を保存して応答の前にプロパティを変えても、本文は保存の後に表示へ戻る", async () => {
    const server = taskRoutes();
    const path = "/api/workspaces/{workspaceId}/tasks/{taskId}";
    const original = server.routes.PATCH![path] as FakeRoute;
    // 両方の PATCH の応答を止めておき、2 つ目を送った後にまとめて返す
    let release = () => {};
    const gate = new Promise<void>((resolve) => (release = resolve));
    const patch = vi.fn(async (init: unknown) => {
      await gate;
      return original(init);
    });
    server.routes.PATCH = { [path]: patch };
    setup({ server });
    await loaded();
    await user().click(screen.getByRole("button", { name: "本文を編集" }));
    await user().type(screen.getByRole("textbox", { name: "本文" }), "保存する本文");
    await user().click(screen.getByRole("button", { name: "保存" }));
    await user().click(screen.getByRole("button", { name: `優先度: ${high.name}` }));
    await user().click(await screen.findByRole("menuitemcheckbox", { name: low.name }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(2));
    await act(async () => release());
    await waitFor(() => expect(screen.queryByRole("textbox", { name: "本文" })).toBeNull());
    expect(await screen.findByText("保存する本文")).toBeTruthy();
  });

  it("期限を消すと PATCH { dueDate: null }", async () => {
    const server = taskRoutes();
    const patch = spy(server.routes, "PATCH", "/api/workspaces/{workspaceId}/tasks/{taskId}");
    setup({ server });
    await loaded();
    const due = screen.getByLabelText("期限") as HTMLInputElement;
    expect(due.value).toBe("2026-12-20");
    // 打っている途中(桁ごと)には送らず、離れたときに送る
    fireEvent.change(due, { target: { value: "0002-12-20" } });
    fireEvent.change(due, { target: { value: "" } });
    expect(patch).not.toHaveBeenCalled();
    fireEvent.blur(due);
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect((patch.mock.calls[0][0] as Params).body).toEqual({ dueDate: null });
  });

  it("削除された選択肢は今の値としてだけ出し、新しくは選べない。選んだ値は変える値だけを送る", async () => {
    const server = taskRoutes({
      tasks: sampleTasks.map((t) =>
        t.id === task2.id ? { ...t, properties: [{ propertyId: priority.id, value: onHold.id }] } : t,
      ),
    });
    const patch = spy(server.routes, "PATCH", "/api/workspaces/{workspaceId}/tasks/{taskId}");
    setup({ server });
    await loaded();
    const trigger = screen.getByRole("button", { name: "優先度: 削除された選択肢" });
    await user().click(trigger);
    const items = screen.getAllByRole("menuitemcheckbox").map((i) => i.textContent);
    expect(items).toEqual([high.name, "中", low.name, "未設定"]);
    expect(items).not.toContain(onHold.name);
    await user().click(screen.getByRole("menuitemcheckbox", { name: low.name }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect((patch.mock.calls[0][0] as Params).body).toEqual({
      properties: [{ propertyId: priority.id, value: low.id }],
    });
  });

  it("閲覧のみのプロジェクトでは編集の入力を出さず、値を読み取りで出す。購読は切り替えられる", async () => {
    setup({ server: taskRoutes({ myRole: "viewer" }) });
    await loaded();
    expect(screen.queryByRole("button", { name: "タイトルを編集" })).toBeNull();
    expect(screen.queryByRole("button", { name: "本文を編集" })).toBeNull();
    expect(screen.queryByLabelText("期限")).toBeNull();
    expect(screen.queryByRole("button", { name: "子タスクを追加" })).toBeNull();
    // メニューごと出さないので「複製」も出ない
    expect(screen.queryByRole("button", { name: "その他の操作" })).toBeNull();
    expect(screen.queryByRole("menuitem", { name: "複製" })).toBeNull();
    expect(screen.queryByRole("region", { name: "コメント入力" })).toBeNull();
    expect(valueOf("ステータス")).toContain("In Progress");
    expect(valueOf("期限")).toBe("12/20");
    expect(await screen.findByRole("button", { name: "購読中" })).toBeTruthy();
  });
});

describe("TaskPage のアクティビティとコメント", () => {
  it("履歴を取れなければ再試行のできる失敗を出し、再試行で履歴とコメントを出す", async () => {
    const server = taskRoutes();
    const path = "/api/workspaces/{workspaceId}/tasks/{taskId}/activities";
    const original = server.routes.GET![path] as FakeRoute;
    let fail = true;
    server.routes.GET![path] = (init) => (fail ? Promise.reject(new Error("network")) : original(init));
    setup({ server });
    await loaded();
    const section = screen.getByRole("region", { name: "アクティビティ" });
    const alert = await within(section).findByRole("alert");
    expect(alert.textContent).toContain("アクティビティを読み込めませんでした");

    fail = false;
    await user().click(within(alert).getByRole("button", { name: "再試行" }));
    expect(await within(section).findByText("佐藤 花子 が タスクを作成")).toBeTruthy();
    expect(within(section).getByText("グループ分け")).toBeTruthy();
  });

  it("履歴とコメントを出し、書いたコメントはアクティビティに加わる", async () => {
    const server = taskRoutes();
    const post = spy(server.routes, "POST", "/api/workspaces/{workspaceId}/tasks/{taskId}/comments");
    setup({ server });
    await loaded();
    expect(await screen.findByText("グループ分け")).toBeTruthy();
    expect(screen.getByText("佐藤 花子 が タスクを作成")).toBeTruthy();

    const area = within(screen.getByRole("region", { name: "コメント入力" })).getByRole("textbox", { name: "コメント" });
    await user().type(area, "詳細から書いた");
    await user().keyboard("{Meta>}{Enter}{/Meta}");
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect((post.mock.calls[0][0] as Params).body).toEqual({ body: "詳細から書いた", agentOptions: [] });
    expect(await screen.findByText("詳細から書いた")).toBeTruthy();
    await waitFor(() => expect((area as HTMLTextAreaElement).value).toBe(""));
  });

  // コメント番号 1 から n までのコメント。最新の 100 件が 1 ページ目になる
  const numbered = (n: number) =>
    Array.from({ length: n }, (_, i) => ({
      ...sampleComments[0],
      id: `old-${i + 1}`,
      taskId: task2.id,
      body: `コメント番号${i + 1}。`,
      mentions: [],
    }));
  const more = { name: "古いコメントをさらに読む" };

  it("コメントは最新の 100 件を出し、「古いコメントをさらに読む」で残りを読み足す。投稿すると取り直して新しいコメントが出る", async () => {
    setup({ server: taskRoutes({ activities: [], comments: numbered(101) }) });

    expect(await screen.findByText("コメント番号101。")).toBeDefined();
    expect(screen.getByText("コメント番号2。")).toBeDefined();
    expect(screen.queryByText("コメント番号1。")).toBeNull();

    await user().click(screen.getByRole("button", more));
    expect(await screen.findByText("コメント番号1。")).toBeDefined();
    expect(screen.queryByRole("button", more)).toBeNull();

    const input = within(screen.getByRole("region", { name: "コメント入力" }));
    await user().type(input.getByRole("textbox", { name: "コメント" }), "新しい投稿");
    await user().click(input.getByRole("button", { name: "送信" }));
    expect(await screen.findByText("新しい投稿")).toBeDefined();
  });

  it("読み足しの間はボタンを押せない。途中で取り直しが起きても読み足しは続く", async () => {
    const server = taskRoutes({ activities: [], comments: numbered(101) });
    const path = "/api/workspaces/{workspaceId}/tasks/{taskId}/comments";
    const list = server.routes.GET![path];
    let release = () => {};
    const held = new Promise<void>((resolve) => (release = resolve));
    server.routes.GET![path] = async (init) => {
      if ((init as { params: { query?: { cursor?: string } } }).params.query?.cursor !== undefined) await held;
      return list(init);
    };
    const { client } = setup({ server });

    await user().click(await screen.findByRole("button", more));
    const loading = screen.getByRole("button", { name: "コメントを読み込み中…" });
    expect(loading).toHaveProperty("disabled", true);

    // SSE の comment.changed と同じ無効化。読み足し中のリクエストは打ち切られる
    await act(async () => {
      void client.invalidateQueries({ queryKey: ["comments", ws, task2.id] });
    });
    await act(async () => release());
    expect(await screen.findByText("コメント番号1。")).toBeDefined();
  });

  it("返信を待つ質問が古いコメントにあるときは、その場で案内して読み足せる", async () => {
    const run = {
      ...sampleAgentRuns[1],
      state: "waiting_reply" as const,
      questions: [{ commentId: "old-1", options: ["はい", "いいえ"], waiting: true }],
    };
    setup({ server: taskRoutes({ activities: [], comments: numbered(101), agentRuns: [run] }) });

    const notice = await screen.findByText("質問は古いコメントにあります");
    expect(screen.queryByRole("group", { name: "答えの選択肢" })).toBeNull();
    await user().click(within(notice.parentElement!).getByRole("button", more));

    expect(await screen.findByRole("group", { name: "答えの選択肢" })).toBeDefined();
    expect(screen.queryByText("質問は古いコメントにあります")).toBeNull();
    expect(screen.getByRole("button", { name: "質問を見る" })).toBeDefined();
  });

  // 時刻を分で指定する
  const minute = (m: number) => new Date(Date.UTC(2026, 11, 1, 0, m)).toISOString();
  // 番号 i のコメントは 2i 分、番号 i の履歴(PR の紐づけ)は i 分
  const timedComments = (n: number) => numbered(n).map((c, i) => ({ ...c, createdAt: minute(2 * (i + 1)) }));
  const timedActivities = (n: number) =>
    Array.from({ length: n }, (_, i) => ({
      id: `act-${i + 1}`,
      kind: "pull_request_linked" as const,
      actor: sampleActivities[0].actor,
      changes: [],
      pullRequest: { repository: "o/r", number: i + 1, url: "https://example.com" },
      at: minute(i + 1),
    }));
  // フィードの並び。コメント番号 n は "cn"、履歴の番号 n は "an"
  const feed = () =>
    [...screen.getByRole("list", { name: "アクティビティ" }).children].flatMap((li) => {
      const comment = /コメント番号(\d+)。/.exec(li.textContent ?? "");
      const activity = /o\/r#(\d+)/.exec(li.textContent ?? "");
      return comment ? [`c${comment[1]}`] : activity ? [`a${activity[1]}`] : [];
    });
  // コメント 150 件と履歴 250 件のうち、from 分以降のものを時刻の順に並べる
  const expected = (from: number) =>
    Array.from({ length: 300 }, (_, i) => i + 1)
      .filter((m) => m >= from)
      .flatMap((m) => [...(m <= 250 ? [`a${m}`] : []), ...(m % 2 === 0 ? [`c${m / 2}`] : [])]);
  const sortedByTime = (items: string[]) => {
    const at = (s: string) => Number(s.slice(1)) * (s.startsWith("c") ? 2 : 1);
    return [...items].sort((a, b) => at(a) - at(b) || a.localeCompare(b));
  };
  const button = (noun: string) => screen.findByRole("button", { name: `古い${noun}をさらに読む` });
  // SSE の task.changed / comment.changed と同じ無効化
  const invalidate = (client: QueryClient, name: "activities" | "comments") =>
    act(() => client.invalidateQueries({ queryKey: [name, ws, task2.id] }));

  it("取り直しで履歴の窓がずれても境は動かず、境のすぐ上のコメントと書きかけの返信が残る", { timeout: 30000 }, async () => {
    const activities = timedActivities(150);
    // 履歴の最新の 100 件は 51 分から。コメント 26 番(52 分)は境のすぐ上
    const comments = timedComments(26).slice(25);
    const { client } = setup({ server: taskRoutes({ comments, activities }) });

    const thread = (await screen.findByText("コメント番号26。")).closest("li")!;
    await user().click(within(thread).getByRole("button", { name: "返信" }));
    await user().type(within(thread).getByRole("textbox", { name: "返信" }), "書きかけ");

    activities.push(...timedActivities(160).slice(150));
    await invalidate(client, "activities");

    await waitFor(() => expect(feed()).toContain("a160"));
    expect(feed()).toContain("c26");
    expect(feed()).toContain("a51");
    expect((within(thread).getByRole("textbox", { name: "返信" }) as HTMLTextAreaElement).value).toBe("書きかけ");
  });

  it("新しいコメントが増えて取り直しても、読み込み済みの一番古いコメントは残る。前回より 3 ページ多く読み足しても届かなければ打ち切る", { timeout: 30000 }, async () => {
    const server = taskRoutes({ activities: [], comments: timedComments(150) });
    const { client } = setup({ server });
    await screen.findByText("コメント番号150。");
    expect(feed()[0]).toBe("c51");

    const add = async (total: number) => {
      server.state.comments.push(...timedComments(total).slice(server.state.comments.length));
      await invalidate(client, "comments");
      await waitFor(() => expect(feed()).toContain(`c${total}`));
    };
    // 読み足しが一覧の先頭まで届いたときは、外すと読み足せないのですべて出す(1 番から)
    await add(160);
    expect(feed()).toContain("c51");
    expect(feed()).toHaveLength(160);

    // 前回の読み足し(1 ページ)より 3 ページ多いところ、最新の 100 件と合わせて 500 件で打ち切る
    await add(700);
    expect(feed()[0]).toBe("c201");
  });

  it("新着が 1 件ずつ届き続けても、表示は増えた分だけ広がり、一番古いスレッドの書きかけは残る。読み足すと穴なく続く", { timeout: 30000 }, async () => {
    const server = taskRoutes({ activities: [], comments: timedComments(600) });
    const { client } = setup({ server });
    const thread = (await screen.findByText("コメント番号501。")).closest("li")!;
    await user().click(within(thread).getByRole("button", { name: "返信" }));
    await user().type(within(thread).getByRole("textbox", { name: "返信" }), "書きかけ");

    const addOne = async () => {
      const total = server.state.comments.length + 1;
      server.state.comments.push(timedComments(total)[total - 1]);
      await invalidate(client, "comments");
      await waitFor(() => expect(feed()).toContain(`c${total}`));
    };
    for (let n = 1; n <= 6; n++) {
      await addOne();
      expect(feed()[0]).toBe("c501");
      expect(feed()).toHaveLength(100 + n);
    }
    expect((within(thread).getByRole("textbox", { name: "返信" }) as HTMLTextAreaElement).value).toBe("書きかけ");

    // 出していなかった読み足し分と、その次のページが続けて出る
    await user().click(await button("コメント"));
    await waitFor(() => expect(feed()[0]).toBe("c307"));
    expect(feed()).toEqual(Array.from({ length: 300 }, (_, i) => `c${i + 307}`));
    await addOne();
    expect(feed()[0]).toBe("c307");
  });

  it("境より古い根でも、出す返信があればスレッドごと出す", async () => {
    const [root, reply, lateReply] = timedComments(100);
    const comments = [
      root,
      { ...reply, parentId: root.id },
      { ...lateReply, parentId: root.id, createdAt: minute(200) },
    ];
    // 履歴の最新の 100 件は 51 分からで、根(2 分)と最初の返信(4 分)はそれより古い
    setup({ server: taskRoutes({ comments, activities: timedActivities(150) }) });

    const replies = await screen.findByRole("list", { name: /のコメントへの返信/ });
    expect(within(replies).getByText("コメント番号2。")).toBeDefined();
    expect(within(replies).getByText("コメント番号3。")).toBeDefined();
    expect(within(replies.closest("li")!).getByText("コメント番号1。")).toBeDefined();
  });

  it("返信を待つ質問を読み込み済みでも、履歴が読み切れていない範囲なら案内を出して読み足せる", { timeout: 30000 }, async () => {
    const run = {
      ...sampleAgentRuns[1],
      state: "waiting_reply" as const,
      questions: [{ commentId: "old-1", options: ["はい", "いいえ"], waiting: true }],
    };
    // 質問のコメントは 2 分で、履歴の最新の 100 件は 51 分から
    setup({ server: taskRoutes({ comments: timedComments(1), activities: timedActivities(150), agentRuns: [run] }) });

    const notice = await screen.findByText("質問は古いコメントにあります");
    expect(screen.queryByText("コメント番号1。")).toBeNull();
    await user().click(within(notice.parentElement!).getByRole("button", { name: "古いアクティビティをさらに読む" }));
    expect(await screen.findByText("コメント番号1。")).toBeDefined();
    expect(screen.queryByText("質問は古いコメントにあります")).toBeNull();
  });

  it("コメントと履歴の両方が読み込めている範囲だけを時刻の順に出し、読み足しても穴ができない", { timeout: 30000 }, async () => {
    setup({ server: taskRoutes({ comments: timedComments(150), activities: timedActivities(250) }) });

    // 最初はコメントが 51 番(102 分)から、履歴が 151 分から。足りないのは履歴
    await screen.findByText("コメント番号150。");
    await waitFor(() => expect(sortedByTime(feed())).toEqual(expected(151)));
    expect(feed()).toHaveLength(expected(151).length);

    // 履歴を読むと 51 分まで届き、次に足りないのはコメント(102 分)
    await user().click(await button("アクティビティ"));
    await waitFor(() => expect(sortedByTime(feed())).toEqual(expected(102)));
    // コメントを読み切ると 2 分まで届き、次に足りないのは履歴(51 分)
    await user().click(await button("アクティビティ"));
    await waitFor(() => expect(sortedByTime(feed())).toEqual(expected(51)));
    // 残りは履歴だけだが、まだ出していないコメントもある
    await user().click(await button("アクティビティ"));
    await waitFor(() => expect(sortedByTime(feed())).toEqual(expected(1)));
    expect(screen.queryByRole("button", { name: /さらに読む/ })).toBeNull();
  });

  it("「コメント」「履歴」の絞り込みは、その側の読み込み済みをすべて出して、その側だけを読み足す", { timeout: 30000 }, async () => {
    setup({ server: taskRoutes({ comments: timedComments(150), activities: timedActivities(250) }) });
    await screen.findByText("コメント番号150。");

    await user().click(screen.getByRole("radio", { name: "コメント" }));
    expect(feed()).toHaveLength(100);
    await user().click(await button("コメント"));
    await waitFor(() => expect(feed()).toHaveLength(150));
    expect(screen.queryByRole("button", { name: /さらに読む/ })).toBeNull();

    await user().click(screen.getByRole("radio", { name: "履歴" }));
    expect(feed()).toHaveLength(100);
    await user().click(await button("履歴"));
    await waitFor(() => expect(feed()).toHaveLength(200));
  });
});

describe("TaskPage の子タスクと関連", () => {
  it("子タスクの追加は親を指定した作成ダイアログで作る", async () => {
    const server = taskRoutes();
    const create = spy(server.routes, "POST", "/api/workspaces/{workspaceId}/projects/{projectId}/tasks");
    setup({ server });
    await loaded();
    const children = screen.getByRole("region", { name: "子タスク" });
    expect(within(children).getByRole("link", { name: /WEB-3/ })).toBeTruthy();
    await user().click(within(children).getByRole("button", { name: "子タスクを追加" }));
    const dialog = await screen.findByRole("dialog", { name: "子タスクを作る" });
    await user().type(within(dialog).getByRole("textbox", { name: "タイトル" }), "細かい作業");
    await user().click(within(dialog).getByRole("button", { name: "作成" }));
    await waitFor(() => expect(create).toHaveBeenCalledTimes(1));
    expect((create.mock.calls[0][0] as Params).body).toMatchObject({ title: "細かい作業", parentId: task2.id });
  });

  it("子タスクの詳細には「子タスクを追加」が無い(2 段まで)", async () => {
    setup({ taskKey: task3.key });
    await loaded(task3.title);
    expect(screen.queryByRole("button", { name: "子タスクを追加" })).toBeNull();
    // タイトルの下の親と、パンくずから親へ戻れる
    expect(screen.getByRole("link", { name: new RegExp(`親タスク.*${task2.key}.*${task2.title}`) })).toBeTruthy();
    expect(screen.getByRole("link", { name: task2.key })).toBeTruthy();
  });

  it("既存のタスクを子タスクに紐づけ、外せる。親や子を持つタスクは候補に出ない", async () => {
    const [task1] = sampleTasks;
    const otherChild = { ...task5, id: "other-child", key: "WEB-6", title: "別の親の子", parentId: task4.id };
    const server = taskRoutes({ tasks: [...sampleTasks, otherChild] });
    const update = spy(server.routes, "PATCH", "/api/workspaces/{workspaceId}/tasks/{taskId}");
    setup({ server });
    await loaded();
    const children = screen.getByRole("region", { name: "子タスク" });
    await openAction("既存のタスクを子タスクにする");
    // 自分・子(WEB-3・WEB-6)・子を持つ WEB-4 は出ない
    expect((await screen.findAllByRole("option")).map((o) => o.textContent)).toEqual([
      `${task1.key} ${task1.title}`,
      `${task5.key} ${task5.title}`,
    ]);
    await user().click(screen.getByRole("option", { name: `${task5.key} ${task5.title}` }));
    expect(await within(children).findByRole("link", { name: new RegExp(task5.key) })).toBeTruthy();
    const link = update.mock.calls[0][0] as Params;
    expect(link.params.path.taskId).toBe(task5.id);
    expect(link.body).toEqual({ parentId: task2.id });

    await unlink(children, task3.key);
    await waitFor(() => expect(update).toHaveBeenCalledTimes(2));
    const removed = update.mock.calls[1][0] as Params;
    expect(removed.params.path.taskId).toBe(task3.id);
    expect(removed.body).toEqual({ parentId: null });
  });

  it("子の側から親を変え、外せる。候補は今の親を除く、親を持たないタスクだけ", async () => {
    const server = taskRoutes();
    const update = spy(server.routes, "PATCH", "/api/workspaces/{workspaceId}/tasks/{taskId}");
    setup({ server, taskKey: task3.key });
    await loaded(task3.title);
    await openAction("親タスクを変更");
    expect((await screen.findAllByRole("option")).map((o) => o.textContent)).toEqual(
      sampleTasks.filter((t) => t.id !== task3.id && t.id !== task2.id).map((t) => `${t.key} ${t.title}`),
    );
    await user().click(screen.getByRole("option", { name: `${task4.key} ${task4.title}` }));
    expect(await screen.findByRole("link", { name: new RegExp(`親タスク.*${task4.key}`) })).toBeTruthy();
    await openAction("親タスクから外す");
    await waitFor(() => expect(update).toHaveBeenCalledTimes(2));
    expect(update.mock.calls.map(([init]) => (init as Params).body)).toEqual([{ parentId: task4.id }, { parentId: null }]);
  });

  it.each([
    ["子を持つタスク", task2, ["既存のタスクを子タスクにする"]],
    ["子タスク", task3, ["親タスクを変更", "親タスクから外す"]],
    ["親も子も無いタスク", task5, ["既存のタスクを子タスクにする", "親タスクを設定"]],
  ])("「その他の操作」に出す親子の項目: %s", async (_, task, expected) => {
    setup({ taskKey: task.key });
    await loaded(task.title);
    await user().click(screen.getByRole("button", { name: "その他の操作" }));
    const items = (await screen.findAllByRole("menuitem")).map((i) => i.textContent ?? "");
    expect(items.slice(0, items.indexOf("関連を追加"))).toEqual(expected);
  });

  it("Viewer には外す操作が無い", async () => {
    setup({ server: taskRoutes({ myRole: "viewer" }) });
    await loaded();
    const children = screen.getByRole("region", { name: "子タスク" });
    expect(within(children).getByRole("link", { name: /WEB-3/ })).toBeTruthy();
    expect(within(children).queryByRole("button")).toBeNull();
  });

  it("関連もプルリクエストも無ければ欄を出さず、読み込めなかったときは知らせる", async () => {
    const server = taskRoutes();
    const relations = spy(server.routes, "GET", relationsPath);
    const { client } = setup({ server });
    await loaded();
    await waitFor(() => expect(relations).toHaveBeenCalled());
    await waitFor(() => expect(client.isFetching()).toBe(0));
    expect(screen.queryByRole("heading", { name: "関連" })).toBeNull();
    expect(screen.queryByRole("heading", { name: "プルリクエスト" })).toBeNull();
    cleanup();

    const failing = taskRoutes();
    failing.routes.GET![relationsPath] = () => {
      throw new ApiError(500, "internal", "failed");
    };
    setup({ server: failing });
    expect(await screen.findByText("関連を読み込めませんでした")).toBeTruthy();
  });

  it("関連を種類ごとの見出しに分けて出し、追加で POST /relations、外すと DELETE", async () => {
    const server = taskRoutes({
      relations: [{ id: "r1", kind: "blocks", direction: "outgoing", taskId: task4.id }],
    });
    const add = spy(server.routes, "POST", relationsPath);
    const remove = spy(server.routes, "DELETE", "/api/workspaces/{workspaceId}/tasks/{taskId}/relations/{relationId}");
    setup({ server });
    await loaded();
    const blocks = await screen.findByRole("region", { name: "ブロックしている" });
    expect(await within(blocks).findByRole("link", { name: new RegExp(task4.title) })).toBeTruthy();
    expect(screen.queryByRole("region", { name: "関連" })).toBeNull();

    await openAction("関連を追加", "関連");
    await user().type(await screen.findByRole("combobox"), "ダーク");
    await user().click(await screen.findByRole("option", { name: `${task5.key} ${task5.title}` }));
    await waitFor(() => expect(add).toHaveBeenCalledTimes(1));
    const call = add.mock.calls[0][0] as Params;
    expect(call.params.path.taskId).toBe(task2.id);
    expect(call.body).toEqual({ targetTaskId: task5.id, kind: "related" });
    const related = await screen.findByRole("region", { name: "関連" });
    expect(await within(related).findByRole("link", { name: new RegExp(task5.title) })).toBeTruthy();

    await unlink(blocks, task4.key);
    await waitFor(() => expect(remove).toHaveBeenCalledTimes(1));
    expect((remove.mock.calls[0][0] as Params).params.path.relationId).toBe("r1");
    await waitFor(() => expect(screen.queryByRole("region", { name: "ブロックしている" })).toBeNull());
  });

  it.each([
    ["相手のタスクが見られない関連は、その旨を出して外せる", 404, "見られないタスク"],
    ["相手のタスクの取得に失敗した関連は、読み込めなかった旨を出して外せる", 500, "タスクを読み込めませんでした"],
  ])("%s", async (_, status, text) => {
    const server = taskRoutes({ relations: [{ id: "r1", kind: "related", direction: "outgoing", taskId: task4.id }] });
    const taskPath = "/api/workspaces/{workspaceId}/tasks/{taskId}";
    const get = server.routes.GET![taskPath];
    server.routes.GET![taskPath] = (init) => {
      if ((init as Params).params.path.taskId === task4.id) throw new ApiError(status, "error", "failed");
      return get(init);
    };
    const remove = spy(server.routes, "DELETE", "/api/workspaces/{workspaceId}/tasks/{taskId}/relations/{relationId}");
    setup({ server });
    await loaded();
    const related = await screen.findByRole("region", { name: "関連" });
    expect(await within(related).findByText(text)).toBeTruthy();
    expect(within(related).queryByText("読み込み中…")).toBeNull();
    await user().click(within(related).getByRole("button", { name: "メニュー" }));
    await user().click(await screen.findByRole("menuitem", { name: "外す" }));
    await waitFor(() => expect(remove).toHaveBeenCalledTimes(1));
    expect((remove.mock.calls[0][0] as Params).params.path.relationId).toBe("r1");
  });

  it("親の設定を断られたら通知を出し、親は変わらない", async () => {
    const server = taskRoutes();
    server.routes.PATCH!["/api/workspaces/{workspaceId}/tasks/{taskId}"] = () => {
      throw new ApiError(400, "validation", "invalid parent");
    };
    setup({ server, taskKey: task5.key });
    await loaded(task5.title);
    await openAction("親タスクを設定");
    await user().click(await screen.findByRole("option", { name: `${task4.key} ${task4.title}` }));
    await waitFor(() => expect(screen.getByTestId("notice").textContent).not.toBe(""));
    expect(screen.queryByRole("link", { name: /^親タスク/ })).toBeNull();
  });

  it("関連の取り直しに失敗しても、読めている一覧を残す", async () => {
    const server = taskRoutes({ relations: [{ id: "r1", kind: "related", direction: "outgoing", taskId: task4.id }] });
    const relations = spy(server.routes, "GET", relationsPath);
    const { client } = setup({ server });
    await loaded();
    const related = await screen.findByRole("region", { name: "関連" });
    expect(await within(related).findByRole("link", { name: new RegExp(task4.title) })).toBeTruthy();
    relations.mockImplementation(() => {
      throw new ApiError(500, "internal", "failed");
    });
    // 失敗は取り直しが終わった後のタイマーで画面に伝わる(TanStack Query の notifyManager)ので、それが描かれるまで待つ
    await act(async () => {
      await client.invalidateQueries({ queryKey: ["relations", ws, task2.id] });
      await new Promise((resolve) => setTimeout(resolve));
    });
    expect(client.getQueryState(["relations", ws, task2.id])?.status).toBe("error");
    expect(within(related).getByRole("link", { name: new RegExp(task4.title) })).toBeTruthy();
    expect(screen.queryByText("関連を読み込めませんでした")).toBeNull();
  });

  it("受信箱のプレビューでも親が出る", async () => {
    setup({ taskKey: task3.key, compact: true });
    // プレビューのタイトルは h2
    await screen.findByRole("heading", { level: 2, name: task3.title });
    expect(screen.getByRole("link", { name: new RegExp(`親タスク.*${task2.key}.*${task2.title}`) })).toBeTruthy();
  });

  it("「ブロックされている」は相手のタスクの関連として足す", async () => {
    const server = taskRoutes();
    const add = spy(server.routes, "POST", relationsPath);
    setup({ server });
    await loaded();
    await openAction("関連を追加", "ブロックされている");
    await user().type(await screen.findByRole("combobox"), "ダーク");
    await user().click(await screen.findByRole("option", { name: `${task5.key} ${task5.title}` }));
    await waitFor(() => expect(add).toHaveBeenCalledTimes(1));
    const call = add.mock.calls[0][0] as Params;
    expect(call.params.path.taskId).toBe(task5.id);
    expect(call.body).toEqual({ targetTaskId: task2.id, kind: "blocks" });
  });

  it("重複元を選ぶと、ステータスを重複扱いに変えて重複元を送る", async () => {
    const server = taskRoutes();
    const update = spy(server.routes, "PATCH", "/api/workspaces/{workspaceId}/tasks/{taskId}");
    setup({ server });
    await loaded();
    await openAction("関連を追加", "重複元");
    await user().click(await screen.findByRole("option", { name: `${task5.key} ${task5.title}` }));
    await waitFor(() => expect(update).toHaveBeenCalledTimes(1));
    const duplicate = sampleStatuses.find((s) => s.duplicate);
    expect((update.mock.calls[0][0] as Params).body).toEqual({ statusId: duplicate?.id, duplicateOf: task5.id });
  });

  it("関連の相手はワークスペースの検索で探し、別のプロジェクトのタスクも選べる。自分と関連済みのタスクは候補に出ない", async () => {
    const server = taskRoutes({
      relations: [{ id: "r1", kind: "related", direction: "outgoing", taskId: task3.id }],
    });
    const search = spy(server.routes, "GET", "/api/workspaces/{workspaceId}/search");
    const add = spy(server.routes, "POST", relationsPath);
    setup({ server });
    await loaded();
    const section = await screen.findByRole("region", { name: "関連" });
    await openAction("関連を追加", "関連");
    const box = await screen.findByRole("combobox");

    // IME の変換中の文字では探さず、確定したら探す
    fireEvent.compositionStart(box);
    fireEvent.change(box, { target: { value: "一" } });
    expect(search).not.toHaveBeenCalled();
    fireEvent.compositionEnd(box);
    await waitFor(() => expect(search).toHaveBeenCalled());
    expect((search.mock.calls.at(-1)?.[0] as { params: { query: { q: string } } }).params.query.q).toBe("一");
    // 「一覧」を含む WEB-2(自分)と WEB-3(関連済み)は出ない
    expect(await screen.findByText("一致するタスクがありません")).toBeTruthy();

    await user().clear(box);
    await user().type(box, "ログイン");
    const options = await screen.findAllByRole("option");
    expect(options.map((o) => o.textContent)).toEqual(
      expect.arrayContaining([`${server.otherTask.key} ${server.otherTask.title}`]),
    );
    await user().click(screen.getByRole("option", { name: `${server.otherTask.key} ${server.otherTask.title}` }));
    await waitFor(() => expect(add).toHaveBeenCalledTimes(1));
    expect((add.mock.calls[0][0] as Params).body).toEqual({ targetTaskId: server.otherTask.id, kind: "related" });
    expect(await within(section).findByRole("link", { name: new RegExp(server.otherTask.title) })).toBeTruthy();
  });

  it("URL を入れて PR を紐づけると POST し、一覧に出る", async () => {
    const server = taskRoutes();
    const post = spy(server.routes, "POST", pullRequestsPath);
    setup({ server });
    await loaded();
    await openAction("PR を紐づける");
    const url = "https://github.com/relaydesk-org/web/pull/77";
    await user().type(await screen.findByRole("textbox", { name: "PR の URL" }), url);
    await user().click(screen.getByRole("button", { name: "紐づける" }));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    const call = post.mock.calls[0][0] as Params;
    expect(call.params.path.taskId).toBe(task2.id);
    expect(call.body).toEqual({ url });
    const section = await screen.findByRole("region", { name: "プルリクエスト" });
    expect(within(section).getByRole("link", { name: /^relaydesk-org\/web #77 / })).toBeTruthy();
    expect(screen.queryByRole("textbox", { name: "PR の URL" })).toBeNull();
  });

  it("紐づけられない URL(400)なら文を出し、入力を残す", async () => {
    setup();
    await loaded();
    await openAction("PR を紐づける");
    const input = await screen.findByRole("textbox", { name: "PR の URL" });
    await user().type(input, "https://example.com/x");
    await user().click(screen.getByRole("button", { name: "紐づける" }));
    expect(
      await screen.findByText(
        "この URL の PR を紐づけられません。GitHub App を入れたアカウントの PR の URL を入れてください",
      ),
    ).toBeTruthy();
    expect((input as HTMLInputElement).value).toBe("https://example.com/x");
    expect(screen.getByTestId("notice").textContent).toBe("");
  });

  it.each([
    ["成功したら一覧に出す", "https://github.com/relaydesk-org/web/pull/77", ""],
    [
      "断られたら(400)通知で知らせる",
      "https://example.com/x",
      "この URL の PR を紐づけられません。GitHub App を入れたアカウントの PR の URL を入れてください",
    ],
  ])("PR の送信中に閉じて別のダイアログを開いても、応答でそちらは閉じない。%s", async (_, url, notice) => {
    const server = taskRoutes();
    const original = server.routes.POST![pullRequestsPath];
    let respond = () => {};
    const gate = new Promise<void>((resolve) => {
      respond = resolve;
    });
    server.routes.POST![pullRequestsPath] = async (init) => {
      await gate;
      return original(init);
    };
    setup({ server });
    await loaded();
    await openAction("PR を紐づける");
    await user().type(await screen.findByRole("textbox", { name: "PR の URL" }), url);
    await user().click(screen.getByRole("button", { name: "紐づける" }));
    await user().keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).toBeNull();
    await openAction("既存のタスクを子タスクにする");
    await screen.findByRole("dialog", { name: "既存のタスクを子タスクにする" });

    respond();
    // ダイアログの外は aria-hidden なので hidden も含めて探す
    if (notice === "") await screen.findByRole("link", { name: /^relaydesk-org\/web #77 /, hidden: true });
    else await waitFor(() => expect(screen.getByTestId("notice").textContent).toBe(notice));
    expect(screen.getByRole("dialog", { name: "既存のタスクを子タスクにする" })).toBeTruthy();
    expect(screen.getByTestId("notice").textContent).toBe(notice);
  });

  it.each([
    ["1 段目", ["PR を紐づける"], "PR を紐づける"],
    ["2 段目", ["関連を追加", "ブロックしている"], "関連を追加: ブロックしている"],
  ])("「その他の操作」の%sから開いたダイアログを Esc で閉じると、フォーカスがボタンに戻る", async (_, [label, sub], title) => {
    setup();
    await loaded();
    await openAction(label, sub);
    await screen.findByRole("dialog", { name: title });
    await user().keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).toBeNull();
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "その他の操作" })));
  });

  it("App が無いワークスペースでは「PR を紐づける」を出さない", async () => {
    const server = taskRoutes({ github: { app: null } });
    const { client } = setup({ server });
    await loaded();
    await waitFor(() => expect(client.isFetching()).toBe(0));
    await user().click(screen.getByRole("button", { name: "その他の操作" }));
    expect(await screen.findByRole("menuitem", { name: "複製" })).toBeTruthy();
    expect(screen.queryByRole("menuitem", { name: "PR を紐づける" })).toBeNull();
  });
});

describe("TaskPage の見られなくなったとき・移動・購読・削除", () => {
  it("取得が 404 なら「このタスクは見られなくなりました」と一覧へ戻るリンク", async () => {
    const server = taskRoutes();
    server.routes.GET!["/api/workspaces/{workspaceId}/tasks/by-key/{key}"] = () => {
      throw new ApiError(404, "not_found", "not found");
    };
    setup({ server });
    expect(await screen.findByText("このタスクは見られなくなりました")).toBeTruthy();
    expect(screen.getByRole("link", { name: "一覧へ戻る" }).getAttribute("href")).toBe(`/w/${ws}/projects`);
  });

  it("見ている途中で消えた(取り直しが 404)ら、そのプロジェクトの一覧へ戻るリンクを出す", async () => {
    const { server, refetchTask, onNavigate } = setup();
    await loaded();
    server.state.tasks = server.state.tasks.filter((t) => t.id !== task2.id);
    await refetchTask();
    expect(await screen.findByText("このタスクは見られなくなりました")).toBeTruthy();
    expect(screen.queryByRole("heading", { level: 1, name: task2.title })).toBeNull();
    const back = screen.getByRole("link", { name: "一覧へ戻る" });
    expect(back.getAttribute("href")).toBe(projectTasksHref);
    await user().click(back);
    expect(onNavigate).toHaveBeenCalledWith(projectTasksHref);
  });

  it("取り直したタスクのキーが URL と違えば、新しいキーを知らせる(URL を置き換える)", async () => {
    const { server, refetchTask, onKeyChange } = setup();
    await loaded();
    expect(onKeyChange).not.toHaveBeenCalled();
    server.state.tasks = server.state.tasks.map((t) => (t.id === task2.id ? { ...t, key: "APP-7" } : t));
    await refetchTask();
    await waitFor(() => expect(onKeyChange).toHaveBeenCalledWith("APP-7"));
  });

  it("詳細から別のタスクへ移っても、前のタスクのキーを知らせず(URL を戻さず)、移った先のタスクを出す", async () => {
    const { changeKey, onKeyChange } = setup();
    await loaded();
    changeKey(task3.key);
    expect(await loaded(task3.title)).toBeTruthy();
    expect(onKeyChange).not.toHaveBeenCalled();
  });

  it("別のプロジェクトへ移すと POST /move し、新しいキーを知らせる", async () => {
    const server = taskRoutes();
    const move = spy(server.routes, "POST", "/api/workspaces/{workspaceId}/tasks/{taskId}/move");
    const { onKeyChange } = setup({ server });
    await loaded();
    await user().click(screen.getByRole("button", { name: "その他の操作" }));
    await user().click(await screen.findByRole("menuitem", { name: "別のプロジェクトへ移す" }));
    const dialog = await screen.findByRole("dialog", { name: "別のプロジェクトへ移す" });
    await user().click(within(dialog).getByRole("option", { name: server.otherProject.name }));
    await user().click(within(dialog).getByRole("button", { name: "移す" }));
    await waitFor(() => expect(move).toHaveBeenCalledTimes(1));
    expect((move.mock.calls[0][0] as Params).body).toEqual({ projectId: server.otherProject.id });
    await waitFor(() => expect(onKeyChange).toHaveBeenCalledWith("APP-1"));
  });

  it("アーカイブ済みのプロジェクトは移し先の選択肢に出ない", async () => {
    const server = taskRoutes();
    const archived = { ...server.otherProject, id: "p-arch", key: "OLD", name: "終わった案件", archived: true };
    server.routes.GET = {
      ...server.routes.GET,
      "/api/workspaces/{workspaceId}/projects": () => ({ data: [sampleProject, server.otherProject, archived] }),
    };
    setup({ server });
    await loaded();
    await user().click(screen.getByRole("button", { name: "その他の操作" }));
    await user().click(await screen.findByRole("menuitem", { name: "別のプロジェクトへ移す" }));
    const dialog = await screen.findByRole("dialog", { name: "別のプロジェクトへ移す" });
    expect(await within(dialog).findByRole("option", { name: server.otherProject.name })).toBeTruthy();
    expect(within(dialog).queryByRole("option", { name: archived.name })).toBeNull();
  });

  it("複製すると POST /clone し、複製のタスクへ移る", async () => {
    const server = taskRoutes();
    const cloned = { ...task2, id: "task-clone", key: "APP-99", title: task2.title };
    const clone = vi.fn(() => ({ data: cloned }));
    server.routes.POST = { ...server.routes.POST, "/api/workspaces/{workspaceId}/tasks/{taskId}/clone": clone };
    const { onNavigate, client } = setup({ server });
    await loaded();
    const invalidate = vi.spyOn(client, "invalidateQueries");
    await user().click(screen.getByRole("button", { name: "その他の操作" }));
    await user().click(await screen.findByRole("menuitem", { name: "複製" }));
    await waitFor(() => expect(clone).toHaveBeenCalledTimes(1));
    expect((clone.mock.calls[0] as unknown as [Params])[0].params.path.taskId).toBe(task2.id);
    await waitFor(() => expect(onNavigate).toHaveBeenCalledWith(`/w/${ws}/tasks/APP-99`));
    // 元には relation_added の履歴と関連が増え、複製は自分の担当になりうる
    const keys = invalidate.mock.calls.map(([filters]) => filters?.queryKey);
    expect(keys).toContainEqual(["relations", ws, task2.id]);
    expect(keys).toContainEqual(["activities", ws, task2.id]);
    expect(keys).toContainEqual(["my-tasks", ws]);
  });

  it.each([
    [403, "タスクを複製する権限がありません"],
    [500, "タスクを複製できませんでした。時間をおいてもう一度試してください"],
  ])("複製に失敗(%i)したら通知を出し、移らない", async (status, message) => {
    const server = taskRoutes();
    server.routes.POST = {
      ...server.routes.POST,
      "/api/workspaces/{workspaceId}/tasks/{taskId}/clone": () => {
        throw new ApiError(status, "x", "x");
      },
    };
    const { onNavigate } = setup({ server });
    await loaded();
    await user().click(screen.getByRole("button", { name: "その他の操作" }));
    await user().click(await screen.findByRole("menuitem", { name: "複製" }));
    await waitFor(() => expect(screen.getByTestId("notice").textContent).toBe(message));
    expect(onNavigate).not.toHaveBeenCalled();
  });

  it("実行中の run があるエージェントへの指定で断られたら(409)、理由を出して入力を残す", async () => {
    const server = taskRoutes();
    server.routes.POST = {
      ...server.routes.POST,
      "/api/workspaces/{workspaceId}/tasks/{taskId}/comments": () => {
        throw new ApiError(409, "conflict", "conflict");
      },
    };
    setup({ server });
    await loaded();
    const area = within(screen.getByRole("region", { name: "コメント入力" })).getByRole("textbox", { name: "コメント" });
    await user().type(area, "追加の依頼");
    await user().keyboard("{Meta>}{Enter}{/Meta}");
    await waitFor(() =>
      expect(screen.getByTestId("notice").textContent).toBe(
        "実行中のエージェントには、この依頼だけのモデル・effort・モードを指定できません。設定を既定に戻して送り直してください",
      ),
    );
    expect((area as HTMLTextAreaElement).value).toBe("追加の依頼");
  });

  it("購読を切り替える", async () => {
    const server = taskRoutes({ subscribed: true });
    const unsubscribe = spy(server.routes, "DELETE", "/api/workspaces/{workspaceId}/tasks/{taskId}/subscription");
    const subscribe = spy(server.routes, "PUT", "/api/workspaces/{workspaceId}/tasks/{taskId}/subscription");
    setup({ server });
    await loaded();
    const on = await screen.findByRole("button", { name: "購読中" });
    expect(on.getAttribute("aria-pressed")).toBe("true");
    await user().click(on);
    await waitFor(() => expect(unsubscribe).toHaveBeenCalledTimes(1));
    const off = await screen.findByRole("button", { name: "購読する" });
    expect(off.getAttribute("aria-pressed")).toBe("false");
    await user().click(off);
    await waitFor(() => expect(subscribe).toHaveBeenCalledTimes(1));
    expect(await screen.findByRole("button", { name: "購読中" })).toBeTruthy();
  });

  it("削除は確認のダイアログの後に DELETE し、プロジェクトの一覧へ移る", async () => {
    const server = taskRoutes();
    const remove = spy(server.routes, "DELETE", "/api/workspaces/{workspaceId}/tasks/{taskId}");
    const { onNavigate } = setup({ server, taskKey: task5.key });
    await loaded(task5.title);
    await user().click(screen.getByRole("button", { name: "その他の操作" }));
    await user().click(await screen.findByRole("menuitem", { name: "削除" }));
    const dialog = await screen.findByRole("dialog", { name: "タスクを削除しますか" });
    expect(remove).not.toHaveBeenCalled();
    await user().click(within(dialog).getByRole("button", { name: "削除する" }));
    await waitFor(() => expect(remove).toHaveBeenCalledTimes(1));
    expect((remove.mock.calls[0][0] as Params).params.path.taskId).toBe(task5.id);
    await waitFor(() => expect(onNavigate).toHaveBeenCalledWith(projectTasksHref));
  });
});

describe("TaskPage の compact(受信箱のプレビュー)", () => {
  it("1 列で タイトル(h2)→ プロパティ → 本文 → アクティビティ → コメント入力 を出し、子タスク・関連・その他の操作は出さない", async () => {
    setup({ compact: true });
    const title = await screen.findByRole("heading", { level: 2, name: task2.title });
    const order = [
      title,
      screen.getByRole("complementary", { name: "プロパティ" }),
      screen.getByRole("region", { name: "本文" }),
      screen.getByRole("heading", { name: "アクティビティ" }),
      screen.getByRole("region", { name: "コメント入力" }),
    ];
    for (let i = 1; i < order.length; i++) {
      expect(order[i - 1].compareDocumentPosition(order[i]) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    }
    expect(screen.queryByRole("heading", { level: 1 })).toBeNull();
    expect(screen.queryByRole("heading", { name: "子タスク" })).toBeNull();
    expect(screen.queryByRole("heading", { name: "関連" })).toBeNull();
    expect(screen.queryByRole("button", { name: "その他の操作" })).toBeNull();
  });

  it("「タスクを開く」で詳細の画面へ移る", async () => {
    const { onNavigate } = setup({ compact: true });
    await user().click(await screen.findByRole("link", { name: "タスクを開く" }));
    expect(onNavigate).toHaveBeenCalledWith(`/w/${ws}/tasks/${task2.key}`);
  });
});
