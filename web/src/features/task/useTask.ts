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

/** タスクの履歴(古い順)。キー `["activities", ws, taskId]`。 */
export function useActivities(workspaceId: string, taskId: string): UseQueryResult<Activity[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["activities", workspaceId, taskId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/tasks/{taskId}/activities", {
        params: { path: { workspaceId, taskId } },
      });
      return required(data, "activities");
    },
  });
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

type CommentPage = { items: Comment[]; next: string | undefined };

// ページは新しい方から順に並ぶので、古いページを前にしてつなぐ(ページの中は作成の古い順)
function oldestFirst(data: InfiniteData<CommentPage>): Comment[] {
  return [...data.pages].reverse().flatMap((p) => p.items);
}

/**
 * タスクのコメント(作成順。削除済みも本文を空にして入る)。最初は最新の 1 ページで、fetchNextPage がそれより古いページを
 * 読み足す。キー `["comments", ws, taskId]`(SSE の comment.changed が無効化し、読んだページを取り直す)。
 */
export function useComments(workspaceId: string, taskId: string): UseInfiniteQueryResult<Comment[]> {
  const { api } = useApp();
  return useInfiniteQuery({
    queryKey: ["comments", workspaceId, taskId],
    initialPageParam: undefined as string | undefined,
    queryFn: async ({ pageParam, signal }): Promise<CommentPage> => {
      const { data, response } = await api.GET("/api/workspaces/{workspaceId}/tasks/{taskId}/comments", {
        params: {
          path: { workspaceId, taskId },
          query: pageParam === undefined ? {} : { cursor: pageParam },
        },
        signal,
      });
      return { items: required(data, "comments"), next: response.headers.get("X-Next-Cursor") ?? undefined };
    },
    getNextPageParam: (last) => last.next,
    select: oldestFirst,
  });
}

// 読み足しが打ち切られたときにやり直す回数の上限
const maxLoadOlderRetries = 3;

/**
 * 表示中の一番古いコメントより古いページを読み足す。読み足しの途中で取り直し(SSE の comment.changed や投稿後の無効化)が
 * 始まると打ち切られるので、古いコメントが読めるまで maxLoadOlderRetries 回までやり直す。
 */
export async function loadOlderComments(query: UseInfiniteQueryResult<Comment[]>): Promise<void> {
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
