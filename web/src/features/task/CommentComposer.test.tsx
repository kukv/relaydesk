import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import type { components } from "../../api/schema.gen";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { failingRoute, fakeApi, pendingRoute, type FakeRoute } from "../../testing/fakeApi";
import {
  sampleAgentRuns,
  sampleAgents,
  sampleMembers,
  sampleProject,
  sampleTasks,
  sampleTeams,
  sampleWorkspace,
} from "../../testing/samples";
import { CommentComposer } from "./CommentComposer";

type Member = components["schemas"]["Member"];
type AgentMentionOption = components["schemas"]["AgentMentionOption"];

const ws = sampleWorkspace.id;
const [hanako, ichiro] = sampleMembers;
const [frontend] = sampleTeams;
const takada: Member = {
  principal: { kind: "user", id: "00000000-0000-4000-8000-0000000000a9" },
  displayName: "高田 たろう",
  role: "member",
  serviceAccount: false,
  automation: false,
};
const coder: Member = {
  principal: { kind: "agent", id: "00000000-0000-4000-8000-0000000000e1" },
  displayName: "coder",
  role: "member",
  serviceAccount: false,
  automation: false,
};

function setup(
  opts: {
    onSubmit?: (body: string, agentOptions: AgentMentionOption[]) => Promise<unknown>;
    onCancel?: () => void;
    initialBody?: string;
    candidates?: FakeRoute;
    agentOptions?: boolean;
    agentRuns?: components["schemas"]["AgentRun"][];
    agentRunsRoute?: FakeRoute;
    reviewerAgentId?: string;
  } = {},
) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  const api = fakeApi({
    GET: {
      // 鈴木 一郎 はワークスペースのメンバーだが、このプロジェクトのメンション候補には居ない
      "/api/workspaces/{workspaceId}/members": () => ({ data: [hanako, ichiro, takada, coder] }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/mention-candidates":
        opts.candidates ??
        (() => ({
          data: { members: [hanako, takada, coder], teams: [frontend] },
        })),
      "/api/workspaces/{workspaceId}/agents": () => ({ data: { enabled: true, canManage: false, agents: sampleAgents } }),
      "/api/workspaces/{workspaceId}/agent-review-settings": () => ({
        data: { reviewerAgentId: opts.reviewerAgentId, maxLines: 1000, reviewerAppRegistered: true, canManage: false },
      }),
      "/api/workspaces/{workspaceId}/tasks/{taskId}/agent-runs":
        opts.agentRunsRoute ?? (() => ({ data: opts.agentRuns ?? [] })),
    },
  });
  const onSubmit = vi.fn(opts.onSubmit ?? (() => Promise.resolve()));
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={api} auth={auth}>
        <CommentComposer
          workspaceId={ws}
          projectId={sampleProject.id}
          taskId={sampleTasks[1].id}
          label="コメント"
          submitLabel="送信"
          initialBody={opts.initialBody}
          onSubmit={onSubmit}
          onCancel={opts.onCancel}
          agentOptions={opts.agentOptions}
        />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  return { onSubmit, area: screen.getByRole("textbox", { name: "コメント" }) as HTMLTextAreaElement };
}

const user = () => userEvent.setup();

async function optionNames() {
  const list = await screen.findByRole("listbox", { name: "メンション候補" });
  // アバター(aria-hidden)の頭文字を除いた文字
  return [...list.querySelectorAll('[role="option"]')].map((o) => {
    const copy = o.cloneNode(true) as HTMLElement;
    copy.querySelectorAll('[aria-hidden="true"]').forEach((n) => n.remove());
    return copy.textContent;
  });
}

afterEach(cleanup);

// Radix の Select は開くときに jsdom に無い関数を呼ぶ
beforeAll(() => {
  Element.prototype.scrollIntoView ??= () => {};
  Element.prototype.hasPointerCapture ??= () => false;
  Element.prototype.releasePointerCapture ??= () => {};
});

// coder(sampleAgents[0])の既定は claude-opus-5-5・high
const coderAgent = sampleAgents[0];
const coderRow = () => screen.findByRole("group", { name: `@${coder.displayName} の設定` });

async function mentionCoder(area: HTMLTextAreaElement) {
  await user().type(area, "見て @co");
  await optionNames();
  await user().keyboard("{Enter}");
}

async function choose(row: HTMLElement, field: string, option: string) {
  await user().click(within(row).getByRole("combobox", { name: field }));
  await user().click(await screen.findByRole("option", { name: option }));
}

describe("CommentComposer の設定欄", () => {
  it("エージェントをメンションすると、既定の値で行が出る", async () => {
    const { area } = setup({ agentOptions: true });
    await mentionCoder(area);
    const row = await coderRow();
    expect(within(row).getByRole("combobox", { name: "モデル" }).textContent).toContain("claude-opus-5-5");
    expect(within(row).getByRole("combobox", { name: "effort" }).textContent).toContain("high");
    expect(within(row).getByRole("combobox", { name: "モード" }).textContent).toContain("Edit");
    expect(within(row).queryByText("変更")).toBeNull();
  });

  it("モードの選択肢に「レビュー」が出て、選ぶと説明が出て、送る指定に入る", async () => {
    const { area, onSubmit } = setup({ agentOptions: true });
    await mentionCoder(area);
    await choose(await coderRow(), "モード", "レビュー");
    const row = await coderRow();
    expect(within(row).getByText("レビュー: エージェントがこのタスクで出した PR を読み、GitHub に指摘を書く。コードは変えない。")).toBeTruthy();
    expect(within(row).getByText("変更")).toBeTruthy();
    await user().click(screen.getByRole("button", { name: /送信/ }));
    expect(onSubmit).toHaveBeenCalledWith(`見て <@agent:${coderAgent.id}> `, [
      { agentId: coderAgent.id, model: "claude-opus-5-5", effort: "high", mode: "review" },
    ]);
  });

  it("レビュー役の行だけ既定のモードが「レビュー」で、そのままなら「変更」が出ず、送る指定に入らない。edit に変えると送る", async () => {
    const { area, onSubmit } = setup({ agentOptions: true, reviewerAgentId: coderAgent.id });
    await mentionCoder(area);
    const row = await coderRow();
    await waitFor(() => expect(within(row).getByRole("combobox", { name: "モード" }).textContent).toContain("レビュー"));
    expect(within(row).queryByText("変更")).toBeNull();
    await user().click(screen.getByRole("button", { name: /送信/ }));
    expect(onSubmit).toHaveBeenCalledWith(`見て <@agent:${coderAgent.id}> `, []);
    await waitFor(() => expect(area.value).toBe(""));
    await mentionCoder(area);
    await choose(await coderRow(), "モード", "Edit");
    expect(within(await coderRow()).getByText("変更")).toBeTruthy();
    await user().click(screen.getByRole("button", { name: /送信/ }));
    expect(onSubmit).toHaveBeenLastCalledWith(`見て <@agent:${coderAgent.id}> `, [
      { agentId: coderAgent.id, model: "claude-opus-5-5", effort: "high", mode: "edit" },
    ]);
  });

  it("レビュー役ともう 1 体を同時にメンションすると、レビュー役の行だけ既定が「レビュー」で、変えた行だけを送る", async () => {
    const reviewerAgent = sampleAgents[1];
    const reviewerMember: Member = {
      principal: { kind: "agent", id: reviewerAgent.id },
      displayName: "reviewer",
      role: "member",
      serviceAccount: false,
      automation: false,
    };
    const { area, onSubmit } = setup({
      agentOptions: true,
      reviewerAgentId: reviewerAgent.id,
      candidates: () => ({ data: { members: [hanako, takada, coder, reviewerMember], teams: [frontend] } }),
    });
    await user().type(area, "見て @co");
    await optionNames();
    await user().keyboard("{Enter}");
    await user().type(area, "@rev");
    await optionNames();
    await user().keyboard("{Enter}");
    const reviewerRow = await screen.findByRole("group", { name: "@reviewer の設定" });
    const coderOnly = await coderRow();
    await waitFor(() =>
      expect(within(reviewerRow).getByRole("combobox", { name: "モード" }).textContent).toContain("レビュー"),
    );
    expect(within(coderOnly).getByRole("combobox", { name: "モード" }).textContent).toContain("Edit");
    expect(within(reviewerRow).queryByText("変更")).toBeNull();
    expect(within(coderOnly).queryByText("変更")).toBeNull();
    await user().click(screen.getByRole("button", { name: /送信/ }));
    expect(onSubmit).toHaveBeenCalledWith(expect.any(String), []);
    await waitFor(() => expect(area.value).toBe(""));

    await user().type(area, "見て @co");
    await optionNames();
    await user().keyboard("{Enter}");
    await user().type(area, "@rev");
    await optionNames();
    await user().keyboard("{Enter}");
    await choose(await coderRow(), "effort", "low");
    await user().click(screen.getByRole("button", { name: /送信/ }));
    expect(onSubmit).toHaveBeenLastCalledWith(expect.any(String), [
      { agentId: coderAgent.id, model: "claude-opus-5-5", effort: "low", mode: "edit" },
    ]);
  });

  it("effort を low に変えて送ると、その行の値をすべて送り、送れたら空に戻す", async () => {
    const { area, onSubmit } = setup({ agentOptions: true });
    await mentionCoder(area);
    await choose(await coderRow(), "effort", "low");
    expect(within(await coderRow()).getByText("変更")).toBeTruthy();
    await user().click(screen.getByRole("button", { name: /送信/ }));
    expect(onSubmit).toHaveBeenCalledWith(`見て <@agent:${coderAgent.id}> `, [
      { agentId: coderAgent.id, model: "claude-opus-5-5", effort: "low", mode: "edit" },
    ]);
    await waitFor(() => expect(area.value).toBe(""));
    expect(screen.queryByRole("group", { name: `@${coder.displayName} の設定` })).toBeNull();
    // もう一度メンションすると既定に戻っている
    await mentionCoder(area);
    expect(within(await coderRow()).getByRole("combobox", { name: "effort" }).textContent).toContain("high");
  });

  it("変えずに送ると agentOptions は空", async () => {
    const { area, onSubmit } = setup({ agentOptions: true });
    await mentionCoder(area);
    await coderRow();
    await user().click(screen.getByRole("button", { name: /送信/ }));
    expect(onSubmit).toHaveBeenCalledWith(`見て <@agent:${coderAgent.id}> `, []);
  });

  it("Explore を選ぶと案内が出る", async () => {
    const { area } = setup({ agentOptions: true });
    await mentionCoder(area);
    await choose(await coderRow(), "モード", "Explore");
    expect(
      await screen.findByText("Explore: コードを扱う道具を渡さないので、PR は作らずコメントで答えて終わる。"),
    ).toBeTruthy();
  });

  it("メンションを消すと設定の行が消え、送らない", async () => {
    const { area, onSubmit } = setup({ agentOptions: true });
    await mentionCoder(area);
    await choose(await coderRow(), "effort", "low");
    await user().clear(area);
    await user().type(area, "やっぱりいい");
    expect(screen.queryByRole("group", { name: `@${coder.displayName} の設定` })).toBeNull();
    await user().click(screen.getByRole("button", { name: /送信/ }));
    expect(onSubmit).toHaveBeenCalledWith("やっぱりいい", []);
  });

  it("実行中の run があるエージェントの行は、run の値で選べず、送らない", async () => {
    const running = {
      ...sampleAgentRuns[1],
      agentId: coderAgent.id,
      model: "claude-sonnet-5-5" as const,
      effort: "medium" as const,
      mode: "explore" as const,
    };
    const { area, onSubmit } = setup({ agentOptions: true, agentRuns: [running] });
    await mentionCoder(area);
    const row = await coderRow();
    await waitFor(() => expect(within(row).getByText("実行中のため変えられない")).toBeTruthy());
    const model = within(row).getByRole("combobox", { name: "モデル" }) as HTMLButtonElement;
    expect(model.textContent).toContain("claude-sonnet-5-5");
    expect(model.disabled).toBe(true);
    expect(within(row).getByRole("combobox", { name: "effort" }).textContent).toContain("medium");
    expect(within(row).getByRole("combobox", { name: "モード" }).textContent).toContain("Explore");
    await user().click(screen.getByRole("button", { name: /送信/ }));
    expect(onSubmit).toHaveBeenCalledWith(`見て <@agent:${coderAgent.id}> `, []);
  });

  it("CI 待ちの run があるエージェントの行も、実行中と同じく変えられない", async () => {
    const waiting = {
      ...sampleAgentRuns[1],
      state: "waiting_ci" as const,
      agentId: coderAgent.id,
      model: "claude-sonnet-5-5" as const,
    };
    const { area } = setup({ agentOptions: true, agentRuns: [waiting] });
    await mentionCoder(area);
    const row = await coderRow();
    await waitFor(() => expect(within(row).getByText("実行中のため変えられない")).toBeTruthy());
    expect((within(row).getByRole("combobox", { name: "モデル" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("確認待ちの run があるエージェントの行も、実行中と同じく変えられない", async () => {
    const waiting = {
      ...sampleAgentRuns[1],
      state: "waiting_reply" as const,
      agentId: coderAgent.id,
      model: "claude-sonnet-5-5" as const,
    };
    const { area } = setup({ agentOptions: true, agentRuns: [waiting] });
    await mentionCoder(area);
    const row = await coderRow();
    await waitFor(() => expect(within(row).getByText("実行中のため変えられない")).toBeTruthy());
    expect((within(row).getByRole("combobox", { name: "モデル" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("既定に戻すで、印が消えて送らなくなる", async () => {
    const { area, onSubmit } = setup({ agentOptions: true });
    await mentionCoder(area);
    await choose(await coderRow(), "effort", "low");
    await user().click(within(await coderRow()).getByRole("button", { name: "既定に戻す" }));
    const row = await coderRow();
    expect(within(row).queryByText("変更")).toBeNull();
    expect(within(row).getByRole("combobox", { name: "effort" }).textContent).toContain("high");
    await user().click(screen.getByRole("button", { name: /送信/ }));
    expect(onSubmit).toHaveBeenCalledWith(`見て <@agent:${coderAgent.id}> `, []);
  });

  it("メンションを消して付け直すと既定に戻る", async () => {
    const { area, onSubmit } = setup({ agentOptions: true });
    await mentionCoder(area);
    await choose(await coderRow(), "effort", "low");
    await user().clear(area);
    await waitFor(() => expect(screen.queryByRole("group", { name: `@${coder.displayName} の設定` })).toBeNull());
    await mentionCoder(area);
    const row = await coderRow();
    expect(within(row).getByRole("combobox", { name: "effort" }).textContent).toContain("high");
    expect(within(row).queryByText("変更")).toBeNull();
    await user().click(screen.getByRole("button", { name: /送信/ }));
    expect(onSubmit).toHaveBeenCalledWith(`見て <@agent:${coderAgent.id}> `, []);
  });

  it("run の一覧を読み込むまでは行を選べず、送らない", async () => {
    const { area, onSubmit } = setup({ agentOptions: true, agentRunsRoute: pendingRoute });
    await mentionCoder(area);
    const row = await coderRow();
    for (const name of ["モデル", "effort", "モード"]) {
      expect((within(row).getByRole("combobox", { name }) as HTMLButtonElement).disabled).toBe(true);
    }
    await user().click(screen.getByRole("button", { name: /送信/ }));
    expect(onSubmit).toHaveBeenCalledWith(`見て <@agent:${coderAgent.id}> `, []);
  });

  it("2 体をメンションして片方だけ変えると、その 1 体分だけ送る", async () => {
    const reviewer: Member = {
      principal: { kind: "agent", id: sampleAgents[1].id },
      displayName: "reviewer",
      role: "member",
      serviceAccount: false,
      automation: false,
    };
    const { area, onSubmit } = setup({
      agentOptions: true,
      candidates: () => ({ data: { members: [hanako, coder, reviewer], teams: [] } }),
    });
    await mentionCoder(area);
    await user().type(area, "@re");
    await optionNames();
    await user().keyboard("{Enter}");
    const reviewerRow = await screen.findByRole("group", { name: "@reviewer の設定" });
    await choose(reviewerRow, "モード", "Explore");
    await user().click(screen.getByRole("button", { name: /送信/ }));
    expect(onSubmit).toHaveBeenCalledWith(`見て <@agent:${coderAgent.id}> <@agent:${reviewer.principal.id}> `, [
      { agentId: reviewer.principal.id, model: "claude-sonnet-5-5", effort: "medium", mode: "explore" },
    ]);
  });
});

describe("CommentComposer", () => {
  it("@ で候補(人・チーム・エージェント)が開き、「た」で絞られ、Enter で本文に @名前 が入り、送るときはトークンになる", async () => {
    const { area, onSubmit } = setup();
    await user().type(area, "確認 @");
    expect(await optionNames()).toEqual([
      "佐藤 花子メンバー",
      "高田 たろうメンバー",
      "coderエージェント",
      "フロントエンドチーム",
    ]);

    await user().type(area, "た");
    expect(await optionNames()).toEqual(["高田 たろうメンバー"]);

    await user().keyboard("{Enter}");
    expect(area.value).toBe(`確認 @${takada.displayName} `);
    expect(area.selectionStart).toBe(area.value.length);
    expect(screen.queryByRole("listbox", { name: "メンション候補" })).toBeNull();
    expect(onSubmit).not.toHaveBeenCalled();

    await user().keyboard("{Meta>}{Enter}{/Meta}");
    expect(onSubmit).toHaveBeenCalledWith(`確認 <@user:${takada.principal.id}> `, []);
  });

  it("編集では本文のトークンを名前で見せ、変えずに送ると元の本文のまま", async () => {
    const body = `<@user:${takada.principal.id}> と <@team:${frontend.id}> に確認`;
    const { area, onSubmit } = setup({ initialBody: body });
    await waitFor(() => expect(area.value).toBe(`@${takada.displayName} と @${frontend.name} に確認`));
    expect(area.readOnly).toBe(false);
    await user().click(screen.getByRole("button", { name: /送信/ }));
    expect(onSubmit).toHaveBeenCalledWith(body, []);
  });

  it("候補を読み込むまで、初期の本文がある入力欄は読み取りのみ", async () => {
    let resolve: (v: unknown) => void = () => {};
    const { area } = setup({
      initialBody: `<@user:${takada.principal.id}> さん`,
      candidates: () => new Promise((r) => (resolve = r)),
    });
    expect(area.readOnly).toBe(true);
    resolve({ data: { members: [takada], teams: [] } });
    await waitFor(() => expect(area.readOnly).toBe(false));
    expect(area.value).toBe(`@${takada.displayName} さん`);
  });

  it("候補を読み込むまで、ファイルの添付はできない", async () => {
    let resolve: (v: unknown) => void = () => {};
    const { area } = setup({
      initialBody: `<@user:${takada.principal.id}> さん`,
      candidates: () => new Promise((r) => (resolve = r)),
    });
    expect((screen.getByRole("button", { name: "ファイルを添付" }) as HTMLButtonElement).disabled).toBe(true);
    resolve({ data: { members: [takada], teams: [] } });
    await waitFor(() => expect(area.readOnly).toBe(false));
    expect((screen.getByRole("button", { name: "ファイルを添付" }) as HTMLButtonElement).disabled).toBe(false);
  });

  it("候補を読み込めなくても、初期の本文のまま編集できる", async () => {
    const body = `<@user:${takada.principal.id}> さん`;
    const { area } = setup({ initialBody: body, candidates: failingRoute });
    await waitFor(() => expect(area.readOnly).toBe(false));
    expect(area.value).toBe(body);
  });

  it("名前を消したメンションは送らず、後から打った @名前 は普通の文字で送る", async () => {
    const { area, onSubmit } = setup({ initialBody: `<@user:${takada.principal.id}> さん` });
    await waitFor(() => expect(area.value).toBe(`@${takada.displayName} さん`));
    const name = `@${takada.displayName}`;
    await user().type(area, "{Backspace}", { initialSelectionStart: 0, initialSelectionEnd: name.length });
    expect(area.value).toBe(" さん");
    await user().type(area, name, { initialSelectionStart: 0, initialSelectionEnd: 0 });
    expect(area.value).toBe(`${name} さん`);
    await user().keyboard("{Meta>}{Enter}{/Meta}");
    expect(onSubmit).toHaveBeenCalledWith(`${name} さん`, []);
  });

  it("候補はメンション候補 API の結果だけを出す", async () => {
    const { area } = setup();
    await user().type(area, "@");
    const names = await optionNames();
    expect(names.some((n) => n?.includes(ichiro.displayName))).toBe(false);
  });

  it("↓ で次の候補へ動き、チームとエージェントもメンションにできる", async () => {
    const { area } = setup();
    await user().type(area, "@");
    await optionNames();
    await user().keyboard("{ArrowDown}{ArrowDown}{ArrowDown}{Enter}");
    expect(area.value).toBe(`@${frontend.name} `);
    await user().type(area, "@co");
    await optionNames();
    await user().keyboard("{Enter}");
    expect(area.value).toBe(`@${frontend.name} @${coder.displayName} `);
  });

  it("日本語の文字の直後の @ でも候補が開き、@名前 に置き換える", async () => {
    const { area } = setup();
    await user().type(area, "確認お願いします@た");
    expect(await optionNames()).toEqual(["高田 たろうメンバー"]);
    await user().keyboard("{Enter}");
    expect(area.value).toBe(`確認お願いします@${takada.displayName} `);
  });

  it("全角の ＠ では候補は開かない", async () => {
    const { area } = setup();
    await user().type(area, "確認お願いします＠た");
    expect(screen.queryByRole("listbox", { name: "メンション候補" })).toBeNull();
  });

  it("メールアドレスを打っても候補は開かない", async () => {
    const { area } = setup();
    await user().type(area, "hanako@example");
    expect(screen.queryByRole("listbox", { name: "メンション候補" })).toBeNull();
  });

  it("候補が開いている間の Esc は候補だけを閉じ、入力と編集を残す", async () => {
    const onCancel = vi.fn();
    const { area } = setup({ onCancel, initialBody: "直す前" });
    await user().type(area, " @た");
    await optionNames();
    await user().keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("listbox", { name: "メンション候補" })).toBeNull());
    expect(onCancel).not.toHaveBeenCalled();
    expect(area.value).toBe("直す前 @た");
  });

  it("⌘Enter で送信し、送れたら入力を空にする", async () => {
    const { area, onSubmit } = setup();
    await user().type(area, "見ました");
    await user().keyboard("{Meta>}{Enter}{/Meta}");
    expect(onSubmit).toHaveBeenCalledWith("見ました", []);
    await waitFor(() => expect(area.value).toBe(""));
  });

  it("Enter だけでは送らず改行する", async () => {
    const { area, onSubmit } = setup();
    await user().type(area, "1 行目{Enter}2 行目");
    expect(onSubmit).not.toHaveBeenCalled();
    expect(area.value).toBe("1 行目\n2 行目");
  });

  it("IME の変換中の Enter と ⌘Enter では送らず、候補も選ばない", async () => {
    const { area, onSubmit } = setup();
    await user().type(area, "送らない");
    fireEvent.keyDown(area, { key: "Enter", metaKey: true, isComposing: true });
    fireEvent.keyDown(area, { key: "Enter", metaKey: true, keyCode: 229 });
    expect(onSubmit).not.toHaveBeenCalled();

    await user().type(area, " @");
    await optionNames();
    fireEvent.keyDown(area, { key: "Enter", isComposing: true });
    fireEvent.keyDown(area, { key: "Enter", keyCode: 229 });
    expect(area.value).toBe("送らない @");
  });

  it("送信中は二重送信できない", async () => {
    const { area, onSubmit } = setup({ onSubmit: () => new Promise(() => {}) });
    await user().type(area, "一度だけ");
    await user().keyboard("{Meta>}{Enter}{/Meta}");
    await user().keyboard("{Meta>}{Enter}{/Meta}");
    const send = screen.getByRole("button", { name: /送信/ }) as HTMLButtonElement;
    expect(send.disabled).toBe(true);
    await user().click(send);
    expect(onSubmit).toHaveBeenCalledTimes(1);
  });

  it("送信に失敗しても入力が残り、もう一度送れる", async () => {
    let fail = true;
    const { area, onSubmit } = setup({
      onSubmit: () => (fail ? Promise.reject(new Error("network")) : Promise.resolve()),
    });
    await user().type(area, "残る文");
    await user().click(screen.getByRole("button", { name: /送信/ }));
    await waitFor(() =>
      expect((screen.getByRole("button", { name: /送信/ }) as HTMLButtonElement).disabled).toBe(false),
    );
    expect(area.value).toBe("残る文");

    fail = false;
    await user().click(screen.getByRole("button", { name: /送信/ }));
    expect(onSubmit).toHaveBeenCalledTimes(2);
    await waitFor(() => expect(area.value).toBe(""));
  });

  it("空白だけでは送らない", async () => {
    const { area, onSubmit } = setup();
    await user().type(area, "   ");
    await user().keyboard("{Meta>}{Enter}{/Meta}");
    expect((screen.getByRole("button", { name: /送信/ }) as HTMLButtonElement).disabled).toBe(true);
    expect(onSubmit).not.toHaveBeenCalled();
  });
});
