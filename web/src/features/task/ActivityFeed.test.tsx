import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  act,
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { components } from "../../api/schema.gen";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { clearNotice } from "../../app/notice";
import { fakeApi, type FakeRoutes } from "../../testing/fakeApi";
import {
  sampleAgentRuns,
  sampleAgents,
  sampleComments,
  sampleLabels,
  sampleMembers,
  sampleMilestones,
  sampleProject,
  sampleProperties,
  sampleStatuses,
  sampleWorkspaceRules,
  sampleTasks,
  sampleTeams,
  sampleWorkspace,
} from "../../testing/samples";
import { ActivityFeed } from "./ActivityFeed";
import type { AgentRun } from "./useAgentRuns";
import { useComments, type Activity, type Comment } from "./useTask";

type Member = components["schemas"]["Member"];
type Params = { params: { path: Record<string, string> }; body?: unknown };

const ws = sampleWorkspace.id;
const task = sampleTasks[1];
const [hanako, ichiro] = sampleMembers;
const [root, reply, deleted, latest] = sampleComments;
const coder: Member = {
  principal: { kind: "agent", id: "00000000-0000-4000-8000-0000000000e1" },
  displayName: "coder",
  role: "member",
  serviceAccount: false,
  automation: false,
};
const members = [...sampleMembers, coder];
const [, todo, doing] = sampleStatuses;

const lookups = {
  members,
  teams: sampleTeams,
  statuses: sampleStatuses,
  labels: sampleLabels,
  milestones: sampleMilestones,
  properties: sampleProperties,
  // 見つからないルールは消えた(404 と同じ null)
  ruleName: (id: string) =>
    sampleWorkspaceRules.find((r) => r.id === id)?.name ?? null,
};
const [cancelRule] = sampleWorkspaceRules;
const goneRuleId = "00000000-0000-4000-8000-0000000011ff";

function server(comments: Comment[] = sampleComments) {
  const state = { comments: [...comments] };
  const routes: FakeRoutes = {
    GET: {
      "/api/workspaces/{workspaceId}/members": () => ({ data: members }),
      "/api/workspaces/{workspaceId}/teams": () => ({ data: sampleTeams }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/mention-candidates":
        () => ({
          data: { members, teams: sampleTeams },
        }),
      "/api/workspaces/{workspaceId}/tasks/{taskId}/comments": () => ({
        data: [...state.comments],
      }),
    },
    POST: {
      "/api/workspaces/{workspaceId}/tasks/{taskId}/comments": vi.fn((init) => {
        const body = (init as Params).body as {
          body: string;
          parentId?: string;
        };
        const created: Comment = {
          ...latest,
          id: `new-${state.comments.length}`,
          author: hanako.principal,
          body: body.body,
          parentId: body.parentId,
          createdAt: "2026-12-12T09:00:00Z",
        };
        state.comments.push(created);
        return { data: created };
      }),
    },
    PATCH: {
      "/api/workspaces/{workspaceId}/comments/{commentId}": vi.fn((init) => {
        const { params, body } = init as Params;
        state.comments = state.comments.map((c) =>
          c.id === params.path.commentId
            ? {
                ...c,
                body: (body as { body: string }).body,
                editedAt: "2026-12-12T09:00:00Z",
              }
            : c,
        );
        return {
          data: state.comments.find((c) => c.id === params.path.commentId),
        };
      }),
    },
    DELETE: {
      "/api/workspaces/{workspaceId}/comments/{commentId}": vi.fn((init) => {
        const id = (init as Params).params.path.commentId;
        state.comments = state.comments.map((c) =>
          c.id === id ? { ...c, body: "", deleted: true } : c,
        );
        return {};
      }),
    },
  };
  return { routes, state };
}

// 一覧は useComments で取り、取り直しの効き目まで確かめる
function Harness({
  activities,
  canComment,
  runs,
}: {
  activities: Activity[];
  canComment: boolean;
  runs?: AgentRun[];
}) {
  const comments = useComments(ws, task.id).data;
  if (comments === undefined) return null;
  return (
    <ActivityFeed
      workspaceId={ws}
      projectId={sampleProject.id}
      taskId={task.id}
      activities={activities}
      comments={comments}
      runs={runs}
      lookups={lookups}
      meId={hanako.principal.id}
      canComment={canComment}
      onNavigate={() => {}}
    />
  );
}

function setup(
  opts: {
    activities?: Activity[];
    canComment?: boolean;
    runs?: AgentRun[];
    srv?: ReturnType<typeof server>;
  } = {},
) {
  const srv = opts.srv ?? server();
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(srv.routes)} auth={auth}>
        <Harness
          activities={opts.activities ?? []}
          canComment={opts.canComment ?? true}
          runs={opts.runs}
        />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  // SSE の comment.changed と同じ無効化
  const refetchComments = () =>
    act(() =>
      client.invalidateQueries({ queryKey: ["comments", ws, task.id] }),
    );
  return { srv, refetchComments };
}

const user = () => userEvent.setup();

const commentOf = (text: string | RegExp) =>
  screen.getByText(text, { exact: false }).closest("article") as HTMLElement;

afterEach(() => {
  cleanup();
  clearNotice();
});

describe("ActivityFeed の run", () => {
  const run = sampleAgentRuns[0];

  it("コメントと時刻の順に並び、「コメント」の絞り込みでは出ない", async () => {
    const early = { ...run, id: "r-early", createdAt: "2026-12-10T08:00:00Z" };
    const late = { ...run, id: "r-late", createdAt: "2026-12-30T08:00:00Z" };
    setup({ runs: [late, early] });
    await screen.findAllByRole("article", { name: `${ichiro.displayName} のコメント` });
    const feed = screen.getByRole("list", { name: "アクティビティ" });
    const top = Array.from(feed.children);
    const runs = screen.getAllByRole("article", { name: "実装担当 の実行" });
    expect(runs).toHaveLength(2);
    expect(top[0].contains(runs[0])).toBe(true);
    expect(top[top.length - 1].contains(runs[1])).toBe(true);
    await user().click(screen.getByRole("radio", { name: "コメント" }));
    expect(screen.queryByRole("article", { name: "実装担当 の実行" })).toBeNull();
    await user().click(screen.getByRole("radio", { name: "履歴" }));
    expect(screen.getAllByRole("article", { name: "実装担当 の実行" })).toHaveLength(2);
  });
});

describe("ActivityFeed の質問", () => {
  // root(ichiro のコメント)を、run が書いた質問として扱う
  const rootText = "列の並びはデザインの見本に合わせてよいですか?";
  const waitingRun: AgentRun = {
    ...sampleAgentRuns[1],
    state: "waiting_reply",
    questions: [{ commentId: root.id, options: ["はい", "いいえ"], waiting: true }],
  };

  it("質問のコメントの下にだけ選択肢が出て、押すとそのコメントへの返信を送る", async () => {
    const { srv } = setup({ runs: [waitingRun] });
    await screen.findAllByRole("article", { name: `${ichiro.displayName} のコメント` });
    const group = await screen.findByRole("group", { name: "答えの選択肢" });
    expect(screen.getAllByRole("group", { name: "答えの選択肢" })).toHaveLength(1);
    expect(commentOf(rootText).contains(group)).toBe(true);
    await user().click(within(group).getByRole("button", { name: "はい" }));
    const post = srv.routes.POST?.["/api/workspaces/{workspaceId}/tasks/{taskId}/comments"] as ReturnType<typeof vi.fn>;
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect((post.mock.calls[0][0] as Params).body).toEqual({ body: "はい", parentId: root.id });
  });

  it("答えたあとの質問は、選択肢が残るが押せない", async () => {
    setup({ runs: [{ ...waitingRun, state: "running", questions: [{ ...waitingRun.questions[0], waiting: false }] }] });
    const group = await screen.findByRole("group", { name: "答えの選択肢" });
    expect((within(group).getByRole("button", { name: "はい" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("コメントできない人には押せない", async () => {
    setup({ runs: [waitingRun], canComment: false });
    const group = await screen.findByRole("group", { name: "答えの選択肢" });
    expect((within(group).getByRole("button", { name: "はい" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("質問を見るで、質問の吹き出しへスクロールする。履歴に絞ると出ない", async () => {
    const scrolled: Element[] = [];
    const original = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function (this: Element) {
      scrolled.push(this);
    };
    try {
      setup({ runs: [waitingRun] });
      await screen.findAllByRole("article", { name: `${ichiro.displayName} のコメント` });
      const bubble = commentOf(rootText);
      await user().click(await screen.findByRole("button", { name: "質問を見る" }));
      expect(scrolled).toEqual([bubble]);
      await user().click(screen.getByRole("radio", { name: "履歴" }));
      expect(screen.getByText("確認待ち")).toBeTruthy();
      expect(screen.queryByRole("button", { name: "質問を見る" })).toBeNull();
    } finally {
      Element.prototype.scrollIntoView = original;
    }
  });

  it("質問のコメントがこのタスクのコメントに無いときは、質問を見るを出さない", async () => {
    setup({ runs: [{ ...waitingRun, questions: [{ commentId: "gone", options: [], waiting: true }] }] });
    await screen.findAllByRole("article", { name: `${ichiro.displayName} のコメント` });
    expect(screen.getByText("確認待ち")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "質問を見る" })).toBeNull();
  });

  it("提案のコメントの下には承認のボタンが出て、選択肢は出ない。提案が 2 つあれば待っている方にだけ出る", async () => {
    const proposal = { subtasks: [{ title: "API を足す", body: "本文", after: [] }], createdTaskIds: [] };
    const { srv } = setup({
      runs: [
        {
          ...waitingRun,
          questions: [
            { commentId: root.id, options: [], waiting: false, proposal },
            { commentId: latest.id, options: [], waiting: true, proposal },
          ],
        },
      ],
    });
    const approve = vi.fn(() => ({}));
    srv.routes.POST!["/api/workspaces/{workspaceId}/agent-runs/{runId}/approve-proposal"] = approve;
    const button = await screen.findByRole("button", { name: "この分け方で作る" });
    expect(commentOf("まで実装しました").contains(button)).toBe(true);
    expect(within(commentOf(rootText)).getByText("この提案は使われませんでした")).toBeTruthy();
    expect(screen.queryByText("返信で答えることもできます")).toBeNull();
    await user().click(button);
    await waitFor(() => expect(approve).toHaveBeenCalledTimes(1));
    expect((approve.mock.calls as unknown as [Params][])[0][0]).toEqual({
      params: { path: { workspaceId: ws, runId: waitingRun.id } },
      body: { commentId: latest.id },
    });
  });
});

describe("ActivityFeed", () => {
  it("コメントはアバターとしっぽ付きの吹き出しで、履歴の行は吹き出しでない 1 行で出す", async () => {
    const activity: Activity = {
      id: "a1",
      kind: "updated",
      actor: { kind: "user", principal: ichiro.principal },
      changes: [{ field: "status", from: todo.id, to: doing.id }],
      at: "2026-12-10T08:00:00Z",
    };
    setup({ activities: [activity] });
    const [comment] = await screen.findAllByRole("article", {
      name: `${ichiro.displayName} のコメント`,
    });
    expect(comment.querySelector("[data-bubble-tail]")).not.toBeNull();
    expect(
      comment.querySelector(`[title="${ichiro.displayName}"]`),
    ).not.toBeNull();

    const row = screen.getByText(
      `${ichiro.displayName} が ステータスを「${todo.name}」から「${doing.name}」に変更`,
    );
    expect(row.closest("[data-bubble]")).toBeNull();
    expect(row.closest("article")).toBeNull();
  });

  it("履歴とコメントを時刻の順に混ぜる", async () => {
    const early: Activity = {
      id: "a-early",
      kind: "created",
      actor: { kind: "user", principal: hanako.principal },
      changes: [],
      at: "2026-12-01T09:00:00Z",
    };
    // 小数部の桁が違う時刻でも時刻として比べる(10:30:00.5 は 10:30 より後)
    const between: Activity = {
      id: "a-between",
      kind: "relation_added",
      actor: { kind: "github" },
      changes: [],
      at: "2026-12-10T10:30:00.5Z",
    };
    setup({ activities: [between, early], srv: server([root, latest]) });
    await screen.findAllByRole("article", {
      name: `${ichiro.displayName} のコメント`,
    });
    const items = screen
      .getAllByRole("listitem")
      .filter(
        (li) =>
          li.parentElement?.getAttribute("aria-label") === "アクティビティ",
      );
    const text = items.map((li) => li.textContent ?? "");
    expect(text[0]).toContain("タスクを作成");
    expect(text[1]).toContain("列の並び");
    expect(text[2]).toContain("関連を追加");
    expect(text[3]).toContain("グループ分け");
  });

  it("返信はスレッドの下に字下げして出す", async () => {
    setup();
    await screen.findAllByRole("article", {
      name: `${ichiro.displayName} のコメント`,
    });
    const replies = screen.getByRole("list", {
      name: `${ichiro.displayName} のコメントへの返信`,
    });
    expect(
      within(replies).getByText("はい、見本の通りでお願いします。"),
    ).toBeTruthy();
    expect(replies.parentElement?.contains(commentOf("列の並び"))).toBe(true);
  });

  it("返信への返信は根のコメントへの返信として送る", async () => {
    const { srv } = setup();
    await screen.findByText("はい、見本の通りでお願いします。");
    await user().click(
      within(commentOf("はい、見本の通り")).getByRole("button", {
        name: "返信",
      }),
    );
    await user().type(
      screen.getByRole("textbox", { name: "返信" }),
      "了解です",
    );
    await user().click(screen.getByRole("button", { name: /返信する/ }));
    const post = srv.routes.POST![
      "/api/workspaces/{workspaceId}/tasks/{taskId}/comments"
    ] as ReturnType<typeof vi.fn>;
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    expect((post.mock.calls[0][0] as Params).body).toEqual({
      body: "了解です",
      parentId: root.id,
      agentOptions: [],
    });
    expect(await screen.findByText("了解です")).toBeTruthy();
    await waitFor(() =>
      expect(screen.queryByRole("textbox", { name: "返信" })).toBeNull(),
    );
  });

  it("自分のコメントにだけ編集・削除のメニューを出し、編集済みは「編集済み」と出す", async () => {
    setup();
    await screen.findByText("はい、見本の通りでお願いします。");
    const mine = commentOf("はい、見本の通り");
    expect(
      within(mine).getByRole("button", { name: "コメントの操作" }),
    ).toBeTruthy();
    expect(within(mine).getByText("編集済み")).toBeTruthy();
    expect(
      within(commentOf("列の並び")).queryByRole("button", {
        name: "コメントの操作",
      }),
    ).toBeNull();
    expect(within(commentOf("列の並び")).queryByText("編集済み")).toBeNull();
  });

  it("削除済みのコメントは「このコメントは削除されました」と出し、メニューを出さない", async () => {
    setup({ srv: server([{ ...deleted, author: hanako.principal }]) });
    const article = (
      await screen.findByText("このコメントは削除されました")
    ).closest("article") as HTMLElement;
    expect(
      within(article).queryByRole("button", { name: "コメントの操作" }),
    ).toBeNull();
  });

  it("自分のコメントを編集して保存する", async () => {
    const { srv } = setup();
    await screen.findByText("はい、見本の通りでお願いします。");
    await user().click(
      within(commentOf("はい、見本の通り")).getByRole("button", {
        name: "コメントの操作",
      }),
    );
    await user().click(await screen.findByRole("menuitem", { name: "編集" }));
    const area = screen.getByRole("textbox", {
      name: "コメントを編集",
    }) as HTMLTextAreaElement;
    expect(area.value).toBe(reply.body);
    await user().clear(area);
    await user().type(area, "直した返信");
    await user().click(screen.getByRole("button", { name: /保存/ }));
    const patch = srv.routes.PATCH![
      "/api/workspaces/{workspaceId}/comments/{commentId}"
    ] as ReturnType<typeof vi.fn>;
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    expect((patch.mock.calls[0][0] as Params).body).toEqual({
      body: "直した返信",
    });
    expect(await screen.findByText("直した返信")).toBeTruthy();
    expect(
      screen.queryByRole("textbox", { name: "コメントを編集" }),
    ).toBeNull();
  });

  it("コメントの編集には、メンションしたエージェントの設定欄を出さず、エージェントと run を読まない", async () => {
    const srv = server();
    const agents = vi.fn(() => ({
      data: { enabled: true, canManage: false, agents: sampleAgents },
    }));
    const runs = vi.fn(() => ({ data: [] }));
    srv.routes.GET!["/api/workspaces/{workspaceId}/agents"] = agents;
    srv.routes.GET!["/api/workspaces/{workspaceId}/tasks/{taskId}/agent-runs"] =
      runs;
    setup({ srv });
    await screen.findByText("はい、見本の通りでお願いします。");
    await user().click(
      within(commentOf("はい、見本の通り")).getByRole("button", {
        name: "コメントの操作",
      }),
    );
    await user().click(await screen.findByRole("menuitem", { name: "編集" }));
    const area = screen.getByRole("textbox", {
      name: "コメントを編集",
    }) as HTMLTextAreaElement;
    await user().type(area, " @co");
    await screen.findByRole("listbox", { name: "メンション候補" });
    await user().keyboard("{Enter}");
    await waitFor(() =>
      expect(area.value).toBe(`${reply.body} @${coder.displayName} `),
    );
    expect(
      screen.queryByRole("group", { name: `@${coder.displayName} の設定` }),
    ).toBeNull();
    expect(agents).not.toHaveBeenCalled();
    expect(runs).not.toHaveBeenCalled();
  });

  it("コメントの編集中に取り直しが来ても、入力中の文字は残る", async () => {
    const { srv, refetchComments } = setup();
    await screen.findByText("はい、見本の通りでお願いします。");
    await user().click(
      within(commentOf("はい、見本の通り")).getByRole("button", {
        name: "コメントの操作",
      }),
    );
    await user().click(await screen.findByRole("menuitem", { name: "編集" }));
    const area = screen.getByRole("textbox", {
      name: "コメントを編集",
    }) as HTMLTextAreaElement;
    await user().clear(area);
    await user().type(area, "編集中の下書き");

    // 他の人が別のコメントを直し、自分のコメントの本文もサーバでは変わった(comment.changed で取り直す)
    srv.state.comments = srv.state.comments.map((c) =>
      c.id === latest.id
        ? { ...c, body: "他の人が直したコメント" }
        : c.id === reply.id
          ? { ...c, body: "サーバの本文" }
          : c,
    );
    await refetchComments();
    expect(await screen.findByText("他の人が直したコメント")).toBeTruthy();
    expect(
      (
        screen.getByRole("textbox", {
          name: "コメントを編集",
        }) as HTMLTextAreaElement
      ).value,
    ).toBe("編集中の下書き");
  });

  it("自分のコメントを確かめてから削除する", async () => {
    const { srv } = setup();
    await screen.findByText("はい、見本の通りでお願いします。");
    await user().click(
      within(commentOf("はい、見本の通り")).getByRole("button", {
        name: "コメントの操作",
      }),
    );
    await user().click(await screen.findByRole("menuitem", { name: "削除" }));
    await user().click(await screen.findByRole("button", { name: "削除する" }));
    const del = srv.routes.DELETE![
      "/api/workspaces/{workspaceId}/comments/{commentId}"
    ] as ReturnType<typeof vi.fn>;
    await waitFor(() => expect(del).toHaveBeenCalledTimes(1));
    expect((del.mock.calls[0][0] as Params).params.path.commentId).toBe(
      reply.id,
    );
    expect(
      await screen.findAllByText("このコメントは削除されました"),
    ).toHaveLength(2);
  });

  it("コメントできない人には返信の入口を出さない", async () => {
    setup({ canComment: false });
    await screen.findByText("はい、見本の通りでお願いします。");
    expect(screen.queryByRole("button", { name: "返信" })).toBeNull();
    expect(screen.queryByRole("button", { name: "コメントの操作" })).toBeNull();
  });

  it("行為者が人・エージェント(誰の依頼か)・ルール・GitHub 連携で表示が分かれる", async () => {
    const base = { kind: "created" as const, changes: [] };
    setup({
      srv: server([]),
      activities: [
        {
          ...base,
          id: "u",
          actor: { kind: "user", principal: hanako.principal },
          at: "2026-12-01T00:00:00Z",
        },
        {
          ...base,
          id: "g",
          actor: {
            kind: "agent",
            principal: coder.principal,
            onBehalfOf: ichiro.principal,
          },
          at: "2026-12-02T00:00:00Z",
        },
        {
          ...base,
          id: "r",
          actor: { kind: "rule", ruleId: cancelRule.id },
          at: "2026-12-03T00:00:00Z",
        },
        {
          ...base,
          id: "x",
          actor: { kind: "rule", ruleId: goneRuleId },
          at: "2026-12-03T12:00:00Z",
        },
        {
          ...base,
          id: "h",
          actor: { kind: "github" },
          at: "2026-12-04T00:00:00Z",
        },
      ],
    });
    expect(
      await screen.findByText(`${hanako.displayName} が タスクを作成`),
    ).toBeTruthy();
    expect(
      screen.getByText(`coder(${ichiro.displayName} の依頼) が タスクを作成`),
    ).toBeTruthy();
    expect(
      screen.getByText(`ルール「${cancelRule.name}」 が タスクを作成`),
    ).toBeTruthy();
    // 名前の引けない(消えた・見られない)ルール
    expect(screen.getByText("削除されたルール が タスクを作成")).toBeTruthy();
    expect(screen.getByText("GitHub 連携 が タスクを作成")).toBeTruthy();
  });

  it("PR の紐づけは GitHub 連携、外しは人の名前で出す", async () => {
    const pullRequest = { repository: "o/r", number: 12, url: "https://github.com/o/r/pull/12" };
    setup({
      srv: server([]),
      activities: [
        {
          id: "l",
          kind: "pull_request_linked",
          actor: { kind: "github" },
          changes: [],
          pullRequest,
          at: "2026-12-01T00:00:00Z",
        },
        {
          id: "u",
          kind: "pull_request_unlinked",
          actor: { kind: "user", principal: hanako.principal },
          changes: [],
          pullRequest,
          at: "2026-12-02T00:00:00Z",
        },
      ],
    });
    expect(await screen.findByText("GitHub 連携 が PR o/r#12 を紐づけました")).toBeTruthy();
    expect(screen.getByText(`${hanako.displayName} が PR o/r#12 の紐づけを外しました`)).toBeTruthy();
  });

  it("ルールのコメントは作者がルールの名前で、編集・削除のメニューを出さない", async () => {
    const ruleComment: Comment = {
      ...latest,
      id: "rc",
      author: undefined,
      ruleId: cancelRule.id,
      body: "自動でキャンセルしました",
    };
    const goneComment: Comment = {
      ...latest,
      id: "gc",
      author: undefined,
      ruleId: goneRuleId,
      body: "消えたルールのコメント",
    };
    setup({ srv: server([ruleComment, goneComment]) });
    const article = await screen.findByRole("article", {
      name: `ルール「${cancelRule.name}」 のコメント`,
    });
    expect(within(article).getByText("自動でキャンセルしました")).toBeTruthy();
    expect(
      within(article).queryByRole("button", { name: "コメントの操作" }),
    ).toBeNull();
    expect(
      screen.getByRole("article", { name: "削除されたルール のコメント" }),
    ).toBeTruthy();
  });

  describe("表示の切り替え", () => {
    const history: Activity = {
      id: "a1",
      kind: "created",
      actor: { kind: "user", principal: hanako.principal },
      changes: [],
      at: "2026-12-01T09:00:00Z",
    };

    it("「コメント」を押すと履歴の行が消えコメントだけ残る", async () => {
      setup({ activities: [history] });
      await screen.findByText("はい、見本の通りでお願いします。");
      expect(
        screen.getByText(`${hanako.displayName} が タスクを作成`),
      ).toBeTruthy();
      await user().click(screen.getByRole("radio", { name: "コメント" }));
      expect(
        screen.queryByText(`${hanako.displayName} が タスクを作成`),
      ).toBeNull();
      expect(screen.getByText("はい、見本の通りでお願いします。")).toBeTruthy();
    });

    it("「履歴」を押すとコメントが消える", async () => {
      setup({ activities: [history] });
      await screen.findByText("はい、見本の通りでお願いします。");
      await user().click(screen.getByRole("radio", { name: "履歴" }));
      expect(screen.queryByText("はい、見本の通りでお願いします。")).toBeNull();
      expect(
        screen.getByText(`${hanako.displayName} が タスクを作成`),
      ).toBeTruthy();
    });

    it("コメントが 0 件で「コメント」を押すと「まだコメントはありません」と出す", async () => {
      setup({ srv: server([]), activities: [history] });
      await user().click(
        await screen.findByRole("radio", { name: "コメント" }),
      );
      expect(screen.getByText("まだコメントはありません")).toBeTruthy();
    });

    it("履歴が 0 件で「履歴」を押すと「まだ履歴はありません」と出し、切り替えは残る", async () => {
      setup();
      await user().click(await screen.findByRole("radio", { name: "履歴" }));
      expect(screen.getByText("まだ履歴はありません")).toBeTruthy();
      expect(
        screen.getByRole("radiogroup", { name: "アクティビティの表示" }),
      ).toBeTruthy();
    });
  });
});
