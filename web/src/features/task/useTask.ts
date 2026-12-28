import {
  keepPreviousData,
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
  type InfiniteData,
  type UseInfiniteQueryResult,
  type UseQueryResult,
} from "@tanstack/react-query";
import { ApiError } from "../../api/client";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";
import type { RuleNames } from "../rules/useRules";
import type { Member } from "../workspace/useMembers";
import type { Task, TaskWithBody } from "../tasks/view";

export type Activity = components["schemas"]["Activity"];
export type Comment = components["schemas"]["Comment"];
export type ActivityActor = components["schemas"]["ActivityActor"];
export type Principal = components["schemas"]["Principal"];
export type TaskRelation = components["schemas"]["TaskRelation"];
export type TaskRelationKind = components["schemas"]["TaskRelationKind"];
export type PullRequest = components["schemas"]["PullRequest"];

function required<T>(data: T | undefined, what: string): T {
  if (data === undefined) {
    throw new Error(`empty ${what} response`);
  }
  return data;
}

/** 見られない・無い(404)。タスクの詳細はこれを「このタスクは見られなくなりました」として出す。 */
export function isGone(error: unknown): boolean {
  return error instanceof ApiError && error.status === 404;
}

/** ID でタスクを取る(キー `["task", ws, id]`。SSE の task.changed / task.removed がこのキーを無効化する)。 */
export function useTask(workspaceId: string, taskId: string | undefined): UseQueryResult<TaskWithBody> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["task", workspaceId, taskId],
    enabled: taskId !== undefined,
    // 404 は見られなくなったことを示すので、取り直しを繰り返さない
    retry: false,
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/tasks/{taskId}", {
        params: { path: { workspaceId, taskId: taskId ?? "" } },
      });
      return required(data, "task");
    },
  });
}

export type TaskByKey = {
  // 見られなくなった(キーでも ID でも 404)ら undefined にする(取り直しの失敗で前の値が残っても出さない)
  task: TaskWithBody | undefined;
  // 404 の前に見ていたタスク(一覧へ戻るリンクの行き先に使う)
  lastSeen: TaskWithBody | undefined;
  gone: boolean;
  // キーが変わり、新しいキーを取っている間に前のキーの値を出している(keepPreviousData)。キーの食い違いを移動とみなさない
  isPlaceholder: boolean;
  isPending: boolean;
  error: unknown;
  refetch: () => void;
  isFetching: boolean;
};

/**
 * キーでタスクを取る。キーで引いたタスクを `["task", ws, id]` にも入れ、以後は ID のキーを見る
 * (SSE の無効化は ID のキーに効く)。移動でキーが変わっても ID は同じなので、取り直したタスクのキーで URL を直せる。
 */
export function useTaskByKey(workspaceId: string, key: string): TaskByKey {
  const { api } = useApp();
  const queryClient = useQueryClient();
  const byKey = useQuery({
    queryKey: ["task-key", workspaceId, key],
    retry: false,
    // URL のキーを新しいキーに置き換えた直後も、前のタスクを出したままにする(入力中の値を保つ)
    placeholderData: keepPreviousData,
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/tasks/by-key/{key}", {
        params: { path: { workspaceId, key } },
      });
      const task = required(data, "task");
      queryClient.setQueryData(["task", workspaceId, task.id], task);
      return task.id;
    },
  });
  const byId = useTask(workspaceId, byKey.data);
  const gone = isGone(byKey.error) || isGone(byId.error);
  const error = byKey.error ?? byId.error;
  return {
    task: gone ? undefined : byId.data,
    lastSeen: byId.data,
    gone,
    isPlaceholder: byKey.isPlaceholderData,
    isPending: byKey.isPending || byId.isPending,
    error,
    refetch: () => void (byKey.isError ? byKey.refetch() : byId.refetch()),
    isFetching: byKey.isFetching || byId.isFetching,
  };
}

/** タスクの関連(相手は ID だけ)。キー `["relations", ws, taskId]`。 */
export function useRelations(workspaceId: string, taskId: string): UseQueryResult<TaskRelation[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["relations", workspaceId, taskId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/tasks/{taskId}/relations", {
        params: { path: { workspaceId, taskId } },
      });
      return required(data, "relations");
    },
  });
}

/**
 * タスクに紐づいた PR。キー `["pull-requests", ws, taskId]`(SSE の task.changed が無効化する)。
 * GitHub 連携が無効だと 404 なので、有効なときだけ取る。
 */
export function usePullRequests(workspaceId: string, taskId: string, enabled: boolean): UseQueryResult<PullRequest[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["pull-requests", workspaceId, taskId],
    enabled,
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/tasks/{taskId}/pull-requests", {
        params: { path: { workspaceId, taskId } },
      });
      return required(data, "pull requests");
    },
  });
}

/** PR の紐づけ・外しの後の取り直し。失敗したとき(404 で消えていた等)は refetchList で一覧だけを取り直す。 */
export function useInvalidatePullRequests(workspaceId: string, task: Task) {
  const queryClient = useQueryClient();
  return {
    refetchList: () => void queryClient.invalidateQueries({ queryKey: ["pull-requests", workspaceId, task.id] }),
    // PR の一覧・履歴と、一覧の印の数(タスク)が変わる
    invalidate: () =>
      Promise.all([
        queryClient.invalidateQueries({ queryKey: ["pull-requests", workspaceId, task.id] }),
        queryClient.invalidateQueries({ queryKey: ["activities", workspaceId, task.id] }),
        queryClient.invalidateQueries({ queryKey: ["task", workspaceId, task.id] }),
        queryClient.invalidateQueries({ queryKey: ["tasks", workspaceId, task.projectId] }),
      ]),
  };
}

/** 自分がタスクを購読しているか。キー `["subscription", ws, taskId]`。切り替えは PUT / DELETE の結果をそのまま入れる。 */
export function useSubscription(workspaceId: string, taskId: string) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  const queryKey = ["subscription", workspaceId, taskId];
  const query = useQuery({
    queryKey,
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/tasks/{taskId}/subscription", {
        params: { path: { workspaceId, taskId } },
      });
      return required(data, "subscription").subscribed;
    },
  });
  const toggle = useMutation({
    mutationFn: async (subscribe: boolean) => {
      const init = { params: { path: { workspaceId, taskId } } };
      const { data } = subscribe
        ? await api.PUT("/api/workspaces/{workspaceId}/tasks/{taskId}/subscription", init)
        : await api.DELETE("/api/workspaces/{workspaceId}/tasks/{taskId}/subscription", init);
      return required(data, "subscription").subscribed;
    },
    onSuccess: (subscribed) => queryClient.setQueryData(queryKey, subscribed),
    onError: () => showNotice("購読を切り替えられませんでした。時間をおいてもう一度試してください"),
  });
  return { query, toggle };
}

type FetchedPage<T> = { items: T[]; next: string | undefined };

type Page<T> = FetchedPage<T> & {
  // このページを一番古いページとするとき、表示に残す一番古い行(読んだ行が無ければ無い)
  anchor: T | undefined;
  // anchor まで届くのに余分に読んだページ数
  extra: number;
};

// index は何ページ目か(最新が 0)。取り直しの最後のページを queryFn が見分けるために持つ
type PageParam = { cursor: string | undefined; index: number };

// ページは新しい方から順に並ぶので、古いページを前にしてつなぐ(ページの中は古い順)
function oldestFirst<T>(pages: FetchedPage<T>[]): T[] {
  return [...pages].reverse().flatMap((p) => p.items);
}

const nextCursor = (response: Response) => response.headers.get("X-Next-Cursor") ?? undefined;

// 1 回の取り直しで、前回より余分に読み足すページ数の上限
const maxBackfillPages = 3;

/**
 * 新しい方からページに分けた一覧を読む。結果は古い順で、fetchNextPage がより古いページを読み足す。
 *
 * 取り直し(無効化)は読んだページ数ぶんを最新から読むので、新しい行が増えたぶん窓が新しい側へずれる。そのまま出すと
 * 表示中の行(書きかけの返信があるスレッドなど)が消えるので、取り直しの最後のページは anchor(前に表示していた一番古い行)
 * に届くまで読み足し、まとめて 1 ページにする。読み足しは前回の数より maxBackfillPages ページ多いところまでで、届かなければ
 * 窓が進むのを許す。
 *
 * 読み足しはページ単位なので anchor より古い行も入る。次のカーソルは読んだ一番古い行の位置なのでページには残し、続きが
 * ある間は結果から外す(次の fetchNextPage で出る)。
 */
function usePagedFeed<T extends { id: string }>(
  queryKey: unknown[],
  fetchPage: (cursor: string | undefined, signal: AbortSignal) => Promise<FetchedPage<T>>,
  timeOf: (item: T) => string,
): UseInfiniteQueryResult<T[]> {
  const queryClient = useQueryClient();
  const time = (item: T) => Date.parse(timeOf(item));
  return useInfiniteQuery({
    queryKey,
    initialPageParam: { cursor: undefined, index: 0 } as PageParam,
    queryFn: async ({ pageParam, signal }): Promise<Page<T>> => {
      let { items, next } = await fetchPage(pageParam.cursor, signal);
      // 取り直しの間、キャッシュには前の結果が残っている。fetchNextPage の index は pages.length になる
      const previous = queryClient.getQueryData<InfiniteData<Page<T>>>(queryKey);
      const last = previous?.pages.at(-1);
      const refetchingLast = previous !== undefined && pageParam.index === previous.pages.length - 1;
      const target = refetchingLast ? last?.anchor : undefined;
      // 読み足した行が fetchNextPage の後の取り直しでも上限に掛からないよう、続きのページは数を引き継ぐ
      if (target === undefined) return { items, next, anchor: items[0], extra: last?.extra ?? 0 };
      const reached = () =>
        items.some((item) => item.id === target.id) || (items[0] !== undefined && time(items[0]) < time(target));
      let extra = 0;
      while (extra < (last?.extra ?? 0) + maxBackfillPages && next !== undefined && !reached()) {
        const older = await fetchPage(next, signal);
        items = [...older.items, ...items];
        next = older.next;
        extra++;
      }
      return { items, next, anchor: reached() ? target : items[0], extra };
    },
    getNextPageParam: (lastPage, pages): PageParam | undefined =>
      lastPage.next === undefined ? undefined : { cursor: lastPage.next, index: pages.length },
    select: ({ pages }) => {
      const items = oldestFirst(pages);
      const { anchor, next } = pages[pages.length - 1];
      // 続きが無ければ、外した行を読み足す手段が無いのですべて出す
      if (anchor === undefined || next === undefined) return items;
      const found = items.findIndex((item) => item.id === anchor.id);
      return items.slice(found >= 0 ? found : Math.max(items.findIndex((item) => time(item) >= time(anchor)), 0));
    },
  });
}

/**
 * タスクの履歴(古い順)。最初は最新の 1 ページで、fetchNextPage がそれより古いページを読み足す。キー
 * `["activities", ws, taskId]`(SSE の task.changed などが無効化し、読み込み済みの範囲を取り直す)。
 */
export function useActivities(workspaceId: string, taskId: string): UseInfiniteQueryResult<Activity[]> {
  const { api } = useApp();
  return usePagedFeed<Activity>(
    ["activities", workspaceId, taskId],
    async (cursor, signal) => {
      const { data, response } = await api.GET("/api/workspaces/{workspaceId}/tasks/{taskId}/activities", {
        params: { path: { workspaceId, taskId }, query: cursor === undefined ? {} : { cursor } },
        signal,
      });
      return { items: required(data, "activities"), next: nextCursor(response) };
    },
    (a) => a.at,
  );
}

/**
 * タスクのコメント(作成順。削除済みも本文を空にして入る)。最初は最新の 1 ページで、fetchNextPage がそれより古いページを
 * 読み足す。キー `["comments", ws, taskId]`(SSE の comment.changed が無効化し、読み込み済みの範囲を取り直す)。
 */
export function useComments(workspaceId: string, taskId: string): UseInfiniteQueryResult<Comment[]> {
  const { api } = useApp();
  return usePagedFeed<Comment>(
    ["comments", workspaceId, taskId],
    async (cursor, signal) => {
      const { data, response } = await api.GET("/api/workspaces/{workspaceId}/tasks/{taskId}/comments", {
        params: { path: { workspaceId, taskId }, query: cursor === undefined ? {} : { cursor } },
        signal,
      });
      return { items: required(data, "comments"), next: nextCursor(response) };
    },
    (c) => c.createdAt,
  );
}

// 読み足しが打ち切られたときにやり直す回数の上限
const maxLoadOlderRetries = 3;

/**
 * 表示中の一番古い行(コメントか履歴)より古いページを読み足す。読み足しの途中で取り直し(SSE のイベントや投稿後の無効化)が
 * 始まると打ち切られるので、古い行が読めるまで maxLoadOlderRetries 回までやり直す。
 */
export async function loadOlder<T extends { id: string }>(query: UseInfiniteQueryResult<T[]>): Promise<void> {
  const oldest = query.data?.[0]?.id;
  let result;
  let retries = 0;
  do {
    // 取り直しの途中なら、それを打ち切らずに待つ(投稿されたコメントを取りこぼさない)
    result = await query.fetchNextPage({ cancelRefetch: false });
    // oldest より前に何も増えていなければ(0)、取り直しで窓の外へ押し出されていれば(-1)やり直す
  } while (
    !result.isError &&
    result.hasNextPage &&
    (result.data?.findIndex((c) => c.id === oldest) ?? -1) <= 0 &&
    retries++ < maxLoadOlderRetries
  );
}

function commentFailedMessage(error: unknown, action: string): string {
  if (error instanceof ApiError && error.status === 403) return "このコメントを扱う権限がありません";
  if (error instanceof ApiError && error.status === 404) return "このコメントは見られなくなりました";
  return `コメントを${action}できませんでした。時間をおいてもう一度試してください`;
}

// コメントの書き込み・編集・削除は別々の mutation にする(mutate ごとの onSuccess は同じ mutation の最後の呼び出しの分しか
// 呼ばれないため)。どれも成功したらコメントの一覧を取り直し、取り直しが済んでから resolve する

/** コメントを書く(返信は parentId に根のコメントの ID。agentOptions はメンションしたエージェントのこの依頼だけの設定)。 */
export function useCreateComment(workspaceId: string, taskId: string) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (input: {
      body: string;
      parentId?: string;
      agentOptions?: components["schemas"]["AgentMentionOption"][];
    }) => {
      const { data } = await api.POST("/api/workspaces/{workspaceId}/tasks/{taskId}/comments", {
        params: { path: { workspaceId, taskId } },
        body: input,
      });
      return required(data, "comment");
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["comments", workspaceId, taskId] }),
    onError: (error) => {
      // 409 は、実行中の run があるエージェントにこの依頼だけの設定を付けたとき(コメントは作られない)。run を取り直して
      // 設定欄を実行中の run の値に揃え、選べなくする
      if (error instanceof ApiError && error.status === 409) {
        void queryClient.invalidateQueries({ queryKey: ["agentRuns", workspaceId, taskId] });
        showNotice(
          "実行中のエージェントには、この依頼だけのモデル・effort・モードを指定できません。設定を既定に戻して送り直してください",
        );
        return;
      }
      showNotice(commentFailedMessage(error, "送信"));
    },
  });
}

/** 自分のコメントの本文を差し替える。 */
export function useUpdateComment(workspaceId: string, taskId: string) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (input: { commentId: string; body: string }) => {
      const { data } = await api.PATCH("/api/workspaces/{workspaceId}/comments/{commentId}", {
        params: { path: { workspaceId, commentId: input.commentId } },
        body: { body: input.body },
      });
      return required(data, "comment");
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["comments", workspaceId, taskId] }),
    onError: (error) => showNotice(commentFailedMessage(error, "保存")),
  });
}

/** 自分のコメントを消す(サーバは削除済みの印だけを残す)。 */
export function useDeleteComment(workspaceId: string, taskId: string) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (commentId: string) => {
      await api.DELETE("/api/workspaces/{workspaceId}/comments/{commentId}", {
        params: { path: { workspaceId, commentId } },
      });
    },
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["comments", workspaceId, taskId] }),
    onError: (error) => showNotice(commentFailedMessage(error, "削除")),
  });
}

/** 最終更新者。API に無いので、アクティビティの最新の行の行為者にする。無ければ作成者。 */
export function lastUpdatedBy(activities: Activity[], task: Task): ActivityActor | Principal {
  const latest = activities.reduce<Activity | undefined>(
    // 小数の桁が可変の時刻を文字列で比べると逆になるので、時刻として比べる
    (acc, a) => (acc === undefined || Date.parse(a.at) >= Date.parse(acc.at) ? a : acc),
    undefined,
  );
  return latest?.actor ?? task.createdBy;
}

/**
 * 履歴の行の行為者。エージェントは誰の依頼かを添える(「coder(佐藤 花子 の依頼)」)。
 * ルール・GitHub 連携と人は actorName と同じ。
 */
export function actorLabel(actor: ActivityActor, members: Member[], ruleName?: RuleNames): string {
  const name = actorName(actor, members, ruleName);
  if (actor.kind !== "agent" || actor.onBehalfOf === undefined) return name;
  return `${name}(${actorName(actor.onBehalfOf, members)} の依頼)`;
}

/**
 * 行為者(ActivityActor)か Principal の表示名。メンバーに見つからなければ「不明なメンバー」。
 * ルールは ruleName で名前を引いて「ルール「<名前>」」、消えた・見られないなら「削除されたルール」。
 * まだ分からない(読み込み中・ruleName が無い)なら「ルール」とだけ出す。
 */
export function actorName(actor: ActivityActor | Principal, members: Member[], ruleName?: RuleNames): string {
  const memberName = (p: Principal) =>
    members.find((m) => m.principal.kind === p.kind && m.principal.id === p.id)?.displayName ?? "不明なメンバー";
  if ("id" in actor) return memberName(actor);
  switch (actor.kind) {
    case "rule": {
      const name = actor.ruleId === undefined ? null : ruleName?.(actor.ruleId);
      if (name === undefined) return "ルール";
      return name === null ? "削除されたルール" : `ルール「${name}」`;
    }
    case "github":
      return "GitHub 連携";
    default:
      return actor.principal ? memberName(actor.principal) : "不明なメンバー";
  }
}

/** コメントの作者の表示名。ルールのコメントは author を持たず ruleId を持つ。 */
export function commentAuthorName(comment: Comment, members: Member[], ruleName?: RuleNames): string {
  return actorName(comment.author ?? { kind: "rule", ruleId: comment.ruleId }, members, ruleName);
}
