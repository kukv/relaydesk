import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { fakeApi, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { projectRoutes, sampleProjectOnlyProperty } from "../../testing/projectRoutes";
import {
  sampleProject,
  sampleProjectRules,
  sampleProperties,
  sampleWorkspace,
  sampleWorkspaceRules,
} from "../../testing/samples";
import { settingsRoutes } from "../../testing/settingsRoutes";
import { WorkflowTab } from "../project/WorkflowTab";
import { SettingsLayout } from "../settings/SettingsLayout";

type Params = { params: { path: Record<string, string> }; body?: unknown };

const ws = sampleWorkspace.id;
const pid = sampleProject.id;
const [cancelRule, brokenRule] = sampleWorkspaceRules;
const [projectRule] = sampleProjectRules;
const [priority, estimate, archived] = sampleProperties;

const workspaceRules = "/api/workspaces/{workspaceId}/rules";
const projectRules = "/api/workspaces/{workspaceId}/projects/{projectId}/rules";
const ruleById = "/api/workspaces/{workspaceId}/rules/{ruleId}";

function spy(routes: FakeRoutes, method: keyof FakeRoutes, path: string, impl?: FakeRoute) {
  const fn = vi.fn(impl ?? (routes[method]?.[path] as FakeRoute));
  routes[method] = { ...routes[method], [path]: fn };
  return fn;
}

const bodyOf = (fn: ReturnType<typeof spy>, i = 0) => (fn.mock.calls[i][0] as Params).body;

function setup(ui: ReactNode, routes: FakeRoutes) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        {ui}
      </AppContextProvider>
    </QueryClientProvider>,
  );
}

const settings = (routes: FakeRoutes) =>
  setup(<SettingsLayout workspaceId={ws} section="rules" onNavigate={vi.fn()} />, routes);
const workflow = (routes: FakeRoutes) =>
  setup(<WorkflowTab workspaceId={ws} projectId={pid} onNavigate={vi.fn()} />, routes);

const user = () => userEvent.setup();

async function choose(scope: HTMLElement, combobox: string, option: string) {
  await user().click(within(scope).getByRole("combobox", { name: combobox }));
  await user().click(await screen.findByRole("option", { name: option }));
}

async function optionsOf(scope: HTMLElement, combobox: string): Promise<string[]> {
  await user().click(within(scope).getByRole("combobox", { name: combobox }));
  const options = (await screen.findAllByRole("option")).map((o) => o.textContent ?? "");
  await user().keyboard("{Escape}");
  return options;
}

async function openCreate() {
  await user().click(await screen.findByRole("button", { name: "ルールを追加" }));
  const dialog = await screen.findByRole("dialog", { name: "ルールを追加" });
  // 定義が揃ってからフォームを出す
  await within(dialog).findByRole("textbox", { name: "名前" });
  return dialog;
}

// Radix の Select は開くときに jsdom に無い関数を呼ぶ
beforeAll(() => {
  Element.prototype.scrollIntoView ??= () => {};
  Element.prototype.hasPointerCapture ??= () => false;
  Element.prototype.releasePointerCapture ??= () => {};
});

afterEach(() => {
  cleanup();
});

describe("RuleEditorDialog", () => {
  it("既定のルール 3 と同じものを画面で作ると、その形で POST する", async () => {
    const { routes } = settingsRoutes();
    const post = spy(routes, "POST", workspaceRules);
    settings(routes);
    const dialog = await openCreate();
    await user().type(within(dialog).getByRole("textbox", { name: "名前" }), "親がキャンセルなら子もキャンセル");
    await choose(dialog, "トリガー", "ステータスの変更");
    await choose(dialog, "変更後", "Cancel(分類)");
    await choose(dialog, "アクション 1 の対象", "子タスク");
    await choose(dialog, "アクション 1 の種類", "ステータスを変える");
    await choose(dialog, "アクション 1 のステータス", "Cancel(分類)");
    await user().click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect(bodyOf(post)).toEqual({
      name: "親がキャンセルなら子もキャンセル",
      enabled: true,
      trigger: { kind: "status_changed", to: { category: "canceled" } },
      conditions: [],
      actions: [
        {
          target: "children",
          kind: "set_status",
          status: { category: "canceled" },
        },
      ],
    });
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "ルールを追加" })).toBeNull());
    expect(await screen.findByText("親がキャンセルなら子もキャンセル")).toBeTruthy();
  });

  it("アクションのステータスの選択肢に重複扱いのステータスを出さない。分類はすべて選べる", async () => {
    const { routes } = settingsRoutes();
    settings(routes);
    const dialog = await openCreate();
    const actionOptions = await optionsOf(dialog, "アクション 1 のステータス");
    expect(actionOptions).not.toContain("Duplicate");
    expect(actionOptions).toContain("Cancel");
    for (const c of ["ToDo", "In Progress", "In Review", "Done", "Cancel"]) {
      expect(actionOptions).toContain(`${c}(分類)`);
    }
    // トリガーの変更後では選べる(重複扱いにしたときも動かせる)
    await choose(dialog, "トリガー", "ステータスの変更");
    expect(await optionsOf(dialog, "変更後")).toContain("Duplicate");
  });

  it("プロジェクトのルールでは、そのプロジェクトで使うプロパティだけを選べる", async () => {
    const routes = projectRoutes();
    // 見積もりは共通の定義だが、このプロジェクトでは選んでいない
    routes.GET = {
      ...routes.GET,
      "/api/workspaces/{workspaceId}/projects/{projectId}/properties": () => ({
        data: [
          { property: priority, selected: true },
          { property: estimate, selected: false },
          { property: archived, selected: true },
          { property: sampleProjectOnlyProperty, selected: false },
        ],
      }),
    };
    workflow(routes);
    const dialog = await openCreate();
    await user().click(within(dialog).getByRole("button", { name: "条件を追加" }));
    await choose(dialog, "条件 1 の種類", "プロパティ");
    const options = await optionsOf(dialog, "条件 1 のプロパティ");
    expect(options).toEqual([priority.name, sampleProjectOnlyProperty.name]);
  });

  it("ワークスペースのルールでは、共通の定義のうちアーカイブしていないものを選べる", async () => {
    const { routes } = settingsRoutes();
    settings(routes);
    const dialog = await openCreate();
    await choose(dialog, "アクション 1 の種類", "プロパティを変える");
    expect(await optionsOf(dialog, "アクション 1 のプロパティ")).toEqual([priority.name, estimate.name]);
  });

  it("プロパティの型ごとに比べ方を出す", async () => {
    const { routes } = settingsRoutes();
    settings(routes);
    const dialog = await openCreate();
    await user().click(within(dialog).getByRole("button", { name: "条件を追加" }));
    await choose(dialog, "条件 1 の種類", "プロパティ");
    await choose(dialog, "条件 1 のプロパティ", estimate.name);
    expect(await optionsOf(dialog, "条件 1 の比べ方")).toEqual(expect.arrayContaining(["より大きい", "より小さい"]));
    await choose(dialog, "条件 1 のプロパティ", priority.name);
    const ops = await optionsOf(dialog, "条件 1 の比べ方");
    expect(ops).toEqual(expect.arrayContaining(["を含む", "を含まない"]));
    expect(ops).not.toContain("より大きい");
  });

  it("サーバーが 400 を返すと文を出し、ダイアログは閉じない", async () => {
    const { routes } = settingsRoutes();
    spy(routes, "POST", workspaceRules, () => {
      throw new ApiError(400, "validation", "a rule needs at least one action");
    });
    settings(routes);
    const dialog = await openCreate();
    await user().type(within(dialog).getByRole("textbox", { name: "名前" }), "壊れる");
    await choose(dialog, "アクション 1 のステータス", "Done(分類)");
    await user().click(within(dialog).getByRole("button", { name: "保存" }));
    const alert = await within(dialog).findByRole("alert");
    expect(alert.textContent).toContain("a rule needs at least one action");
    expect(screen.getByRole("dialog", { name: "ルールを追加" })).toBeTruthy();
  });

  it("選んでいない項目があると、印を付けて保存しない。選べば保存できる", async () => {
    const { routes } = settingsRoutes();
    const post = spy(routes, "POST", workspaceRules);
    settings(routes);
    const dialog = await openCreate();
    await user().type(within(dialog).getByRole("textbox", { name: "名前" }), "未入力");
    const status = within(dialog).getByRole("combobox", { name: "アクション 1 のステータス" });
    // 開いたばかりでは印を付けない
    expect(status.getAttribute("aria-invalid")).toBeNull();
    await user().click(within(dialog).getByRole("button", { name: "保存" }));
    expect((await within(dialog).findByRole("alert")).textContent).toContain("未入力の項目があります");
    expect(status.getAttribute("aria-invalid")).toBe("true");
    expect(post).not.toHaveBeenCalled();

    await user().click(within(dialog).getByRole("button", { name: "条件を追加" }));
    await choose(dialog, "条件 1 の種類", "ラベル");
    expect(within(dialog).getByRole("combobox", { name: "条件 1 のラベル" }).getAttribute("aria-invalid")).toBe("true");
    await choose(dialog, "条件 1 のラベル", "バグ");
    await choose(dialog, "アクション 1 のステータス", "Done(分類)");
    expect(within(dialog).queryByRole("alert")).toBeNull();
    expect(status.getAttribute("aria-invalid")).toBeNull();
    await user().click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
  });

  it("コメントの本文が空なら印を付けて保存しない", async () => {
    const { routes } = settingsRoutes();
    const post = spy(routes, "POST", workspaceRules);
    settings(routes);
    const dialog = await openCreate();
    await user().type(within(dialog).getByRole("textbox", { name: "名前" }), "本文なし");
    await choose(dialog, "アクション 1 の種類", "コメントを書く");
    await user().click(within(dialog).getByRole("button", { name: "保存" }));
    expect((await within(dialog).findByRole("alert")).textContent).toContain("未入力の項目があります");
    expect(within(dialog).getByRole("textbox", { name: "アクション 1 の本文" }).getAttribute("aria-invalid")).toBe("true");
    expect(post).not.toHaveBeenCalled();
  });

  it("消えた・重複扱いのステータスは空欄にせず「ステータスを選ぶ」と出し、選び直しを求める", async () => {
    const { routes } = settingsRoutes();
    const duplicate = "00000000-0000-4000-8000-000000000b07";
    const gone = "00000000-0000-4000-8000-0000000fffff";
    const stale = {
      ...cancelRule,
      trigger: { kind: "status_changed" as const, to: { statusId: gone } },
      actions: [{ kind: "set_status" as const, target: "self" as const, status: { statusId: duplicate } }],
    };
    routes.GET = { ...routes.GET, [workspaceRules]: () => ({ data: [stale] }) };
    const patch = spy(routes, "PATCH", ruleById);
    settings(routes);
    await user().click(await screen.findByRole("button", { name: `${stale.name} のメニュー` }));
    await user().click(await screen.findByRole("menuitem", { name: "編集" }));
    const dialog = await screen.findByRole("dialog", { name: "ルールを編集" });
    await within(dialog).findByRole("textbox", { name: "名前" });
    const to = within(dialog).getByRole("combobox", { name: "変更後" });
    const action = within(dialog).getByRole("combobox", { name: "アクション 1 のステータス" });
    expect(to.textContent).toContain("ステータスを選ぶ");
    expect(action.textContent).toContain("ステータスを選ぶ");
    await user().click(within(dialog).getByRole("button", { name: "保存" }));
    expect(to.getAttribute("aria-invalid")).toBe("true");
    expect(action.getAttribute("aria-invalid")).toBe("true");
    expect(patch).not.toHaveBeenCalled();
  });

  it("名前が空のままでは保存できない", async () => {
    const { routes } = settingsRoutes();
    const post = spy(routes, "POST", workspaceRules);
    settings(routes);
    const dialog = await openCreate();
    const save = within(dialog).getByRole("button", { name: "保存" });
    expect(save.hasAttribute("disabled")).toBe(true);
    await user().type(within(dialog).getByRole("textbox", { name: "名前" }), "   ");
    expect(save.hasAttribute("disabled")).toBe(true);
    expect(post).not.toHaveBeenCalled();
  });

  it("編集では今の中身を出し、5 項目すべてを PATCH で送る(無効のままにする)", async () => {
    const { routes } = settingsRoutes();
    const patch = spy(routes, "PATCH", ruleById);
    settings(routes);
    await user().click(
      await screen.findByRole("button", {
        name: `${brokenRule.name} のメニュー`,
      }),
    );
    await user().click(await screen.findByRole("menuitem", { name: "編集" }));
    const dialog = await screen.findByRole("dialog", { name: "ルールを編集" });
    const name = await within(dialog).findByRole("textbox", { name: "名前" });
    expect((name as HTMLInputElement).value).toBe(brokenRule.name);
    // 消えたラベルは選び直す
    await choose(dialog, "アクション 1 のラベル", "UI");
    await user().click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect((patch.mock.calls[0][0] as Params).params.path.ruleId).toBe(brokenRule.id);
    expect(bodyOf(patch)).toEqual({
      name: brokenRule.name,
      enabled: false,
      trigger: { kind: "task_created" },
      conditions: [],
      actions: [
        {
          kind: "add_label",
          target: "self",
          labelId: "00000000-0000-4000-8000-000000000f02",
        },
      ],
    });
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "ルールを編集" })).toBeNull());
  });

  it("ワークフロータブの追加はプロジェクトの層に作る", async () => {
    const routes = projectRoutes();
    const post = spy(routes, "POST", projectRules);
    workflow(routes);
    await screen.findByText(projectRule.name);
    const dialog = await openCreate();
    await user().type(within(dialog).getByRole("textbox", { name: "名前" }), "コメントで知らせる");
    await choose(dialog, "トリガー", "コメントの追加");
    await choose(dialog, "アクション 1 の種類", "コメントを書く");
    await user().type(within(dialog).getByRole("textbox", { name: "アクション 1 の本文" }), "確認しました");
    await user().click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect((post.mock.calls[0][0] as Params).params.path.projectId).toBe(pid);
    expect(bodyOf(post)).toEqual({
      name: "コメントで知らせる",
      enabled: true,
      trigger: { kind: "comment_added" },
      conditions: [],
      actions: [{ kind: "post_comment", target: "self", body: "確認しました" }],
    });
  });

  it("プロパティを変えるアクションは、詳細の欄と同じ入力で型の値を送る", async () => {
    const { routes } = settingsRoutes();
    const post = spy(routes, "POST", workspaceRules);
    settings(routes);
    const dialog = await openCreate();
    await user().type(within(dialog).getByRole("textbox", { name: "名前" }), "見積もりを入れる");
    await choose(dialog, "アクション 1 の種類", "プロパティを変える");
    await choose(dialog, "アクション 1 のプロパティ", estimate.name);
    const value = within(within(dialog).getByRole("group", { name: "アクション 1 の値" })).getByRole("spinbutton");
    await user().type(value, "3");
    await user().click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect((bodyOf(post) as { actions: unknown }).actions).toEqual([
      { kind: "set_property", target: "self", propertyId: estimate.id, value: 3 },
    ]);
  });

  it("条件の行を足して消せる", async () => {
    const { routes } = settingsRoutes();
    const post = spy(routes, "POST", workspaceRules);
    settings(routes);
    const dialog = await openCreate();
    await user().type(within(dialog).getByRole("textbox", { name: "名前" }), "子タスクだけ");
    await user().click(within(dialog).getByRole("button", { name: "条件を追加" }));
    await user().click(within(dialog).getByRole("button", { name: "条件を追加" }));
    await choose(dialog, "条件 1 の種類", "ラベル");
    await choose(dialog, "条件 1 のラベル", "バグ");
    await choose(dialog, "条件 2 の種類", "子タスクかどうか");
    await choose(dialog, "条件 2 の値", "子タスクである");
    await user().click(within(dialog).getByRole("button", { name: "条件 1 を削除" }));
    await choose(dialog, "アクション 1 のステータス", "Done(分類)");
    await user().click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect((bodyOf(post) as { conditions: unknown }).conditions).toEqual([{ kind: "is_subtask", subtask: true }]);
  });

  it("既存のルールのステータスのトリガーを読み直せる", async () => {
    const { routes } = settingsRoutes();
    settings(routes);
    await user().click(
      await screen.findByRole("button", {
        name: `${cancelRule.name} のメニュー`,
      }),
    );
    await user().click(await screen.findByRole("menuitem", { name: "編集" }));
    const dialog = await screen.findByRole("dialog", { name: "ルールを編集" });
    await within(dialog).findByRole("textbox", { name: "名前" });
    expect(within(dialog).getByRole("combobox", { name: "トリガー" }).textContent).toContain("ステータスの変更");
    expect(within(dialog).getByRole("combobox", { name: "変更後" }).textContent).toContain("Cancel(分類)");
    expect(within(dialog).getByRole("combobox", { name: "アクション 1 の対象" }).textContent).toContain("子タスク");
  });

  it("PR のトリガー 4 つと条件「紐づいた PR がすべてマージ済み」を選べる", async () => {
    const { routes } = settingsRoutes();
    settings(routes);
    const dialog = await openCreate();
    expect(await optionsOf(dialog, "トリガー")).toEqual(
      expect.arrayContaining([
        "PR が作られたとき",
        "PR がマージされたとき",
        "PR がマージされずに閉じられたとき",
        "PR がレビューされたとき",
      ]),
    );
    await user().click(within(dialog).getByRole("button", { name: "条件を追加" }));
    expect(await optionsOf(dialog, "条件 1 の種類")).toContain("紐づいた PR がすべてマージ済み");
  });

  it("レビューの結果の選択を保存の本文の review にする", async () => {
    const { routes } = settingsRoutes();
    const post = spy(routes, "POST", workspaceRules);
    settings(routes);
    const dialog = await openCreate();
    await user().type(within(dialog).getByRole("textbox", { name: "名前" }), "承認されたら完了");
    await choose(dialog, "トリガー", "PR がレビューされたとき");
    expect(await optionsOf(dialog, "レビューの結果")).toEqual(["承認・変更の要求のどちらでも", "承認", "変更の要求"]);
    await choose(dialog, "レビューの結果", "承認");
    await user().click(within(dialog).getByRole("button", { name: "条件を追加" }));
    await choose(dialog, "条件 1 の種類", "紐づいた PR がすべてマージ済み");
    await choose(dialog, "アクション 1 のステータス", "Done(分類)");
    await user().click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    const body = bodyOf(post) as { trigger: unknown; conditions: unknown };
    expect(body.trigger).toEqual({ kind: "pull_request_reviewed", review: "approved" });
    expect(body.conditions).toEqual([{ kind: "all_pull_requests_merged" }]);
  });

  describe("既存の PR のレビューのルール", () => {
    const prRule = {
      ...cancelRule,
      name: "変更の要求なら差し戻す",
      trigger: { kind: "pull_request_reviewed" as const, review: "changes_requested" as const },
      conditions: [{ kind: "all_pull_requests_merged" as const }],
    };

    async function openEdit(routes: FakeRoutes) {
      routes.GET = { ...routes.GET, [workspaceRules]: () => ({ data: [prRule] }) };
      settings(routes);
      await user().click(await screen.findByRole("button", { name: `${prRule.name} のメニュー` }));
      await user().click(await screen.findByRole("menuitem", { name: "編集" }));
      const dialog = await screen.findByRole("dialog", { name: "ルールを編集" });
      await within(dialog).findByRole("textbox", { name: "名前" });
      return dialog;
    }

    it("トリガー・結果・条件を読み直し、「どちらでも」にすると review を送らない", async () => {
      const { routes } = settingsRoutes();
      const patch = spy(routes, "PATCH", ruleById);
      const dialog = await openEdit(routes);
      expect(within(dialog).getByRole("combobox", { name: "トリガー" }).textContent).toContain("PR がレビューされたとき");
      expect(within(dialog).getByRole("combobox", { name: "レビューの結果" }).textContent).toContain("変更の要求");
      expect(within(dialog).getByRole("combobox", { name: "条件 1 の種類" }).textContent).toContain(
        "紐づいた PR がすべてマージ済み",
      );
      await choose(dialog, "レビューの結果", "承認・変更の要求のどちらでも");
      await user().click(within(dialog).getByRole("button", { name: "保存" }));
      await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
      expect((bodyOf(patch) as { trigger: unknown }).trigger).toEqual({ kind: "pull_request_reviewed" });
    });

    it("レビュー以外のトリガーに切り替えると review を落とす", async () => {
      const { routes } = settingsRoutes();
      const patch = spy(routes, "PATCH", ruleById);
      const dialog = await openEdit(routes);
      await choose(dialog, "トリガー", "PR がマージされたとき");
      expect(within(dialog).queryByRole("combobox", { name: "レビューの結果" })).toBeNull();
      await user().click(within(dialog).getByRole("button", { name: "保存" }));
      await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
      expect((bodyOf(patch) as { trigger: unknown }).trigger).toEqual({ kind: "pull_request_merged" });
    });
  });
});
