import { CheckCheck } from "lucide-react";
import { useCallback, useEffect, useId, useRef, useState } from "react";
import { spaClick } from "../../app/spaLink";
import { useIsNarrow } from "../../app/useIsNarrow";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { InboxDayHeading } from "../../ui/Inbox";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { Spinner } from "../../ui/Spinner";
import { useRuleNames, type RuleNames } from "../rules/useRules";
import { TaskPage } from "../task/TaskPage";
import { actorName } from "../task/useTask";
import { addDays, shortDay, todayString } from "../tasks/dates";
import { useMembers, type Member } from "../workspace/useMembers";
import { useServiceAccounts, withDeletedServiceAccounts } from "../workspace/useServiceAccounts";
import { useUnreadCount } from "../workspace/useUnreadCounts";
import { NotificationRow } from "./NotificationRow";
import {
  useNotifications,
  useReadAllNotifications,
  useSetNotificationRead,
  useSnoozeNotification,
  type Notification,
  type NotificationView,
} from "./useNotifications";

// 受信箱(見本 A-inbox、デザイン §8.2)。左に通知の一覧、右に選んだ通知のタスク(TaskPage の compact)。
// スマホの幅では一覧だけで、行を選ぶとタスクの詳細へ移る。経路に依存しない(遷移は onNavigate で受ける)。

type Props = {
  workspaceId: string;
  onNavigate: (href: string) => void;
};

type Filter = "all" | "unread" | "waiting" | "snoozed";

const filters: { value: Filter; label: string }[] = [
  { value: "all", label: "すべて" },
  { value: "unread", label: "未読" },
  { value: "waiting", label: "確認待ち" },
  { value: "snoozed", label: "スヌーズ中" },
];

// 絞り込みに対応する API の view。未読は inbox の未読だけに絞る
const notificationView = (filter: Filter): NotificationView =>
  filter === "snoozed" || filter === "waiting" ? filter : "inbox";

// 下からこの距離まで来たら続きを取る
const LOAD_MORE_PX = 200;

type DayGroup = { label: string; items: { n: Notification; time: string }[] };

const pad = (n: number) => String(n).padStart(2, "0");

// 作成日時をローカルの日で 今日・昨日・それ以前 に分ける。時刻は今日・昨日なら HH:mm、それ以前は M/D
function dayGroups(notifications: Notification[], now: Date): DayGroup[] {
  const today = todayString(now);
  const yesterday = addDays(today, -1);
  const groups: DayGroup[] = [
    { label: "今日", items: [] },
    { label: "昨日", items: [] },
    { label: "それ以前", items: [] },
  ];
  for (const n of notifications) {
    const at = new Date(n.createdAt);
    const day = todayString(at);
    const recent = day >= yesterday;
    const time = recent ? `${pad(at.getHours())}:${pad(at.getMinutes())}` : shortDay(day, today);
    groups[day >= today ? 0 : recent ? 1 : 2].items.push({ n, time });
  }
  return groups.filter((g) => g.items.length > 0);
}

// 行為者がルールの通知のルールの ID
const ruleIdsOf = (notifications: Notification[]) =>
  notifications.flatMap((n) => (n.actor.kind === "rule" && n.actor.ruleId !== undefined ? [n.actor.ruleId] : []));

export function InboxPage({ workspaceId, onNavigate }: Props) {
  const narrow = useIsNarrow();
  const [filter, setFilter] = useState<Filter>("all");
  // 選んだ通知(ID)とそのタスクのキー。スヌーズや未読の絞り込みで行が消えても右のタスクは出し続ける
  const [selected, setSelected] = useState<{ id: string; taskKey: string } | null>(null);
  const query = useNotifications(workspaceId, notificationView(filter), filter === "unread");
  const unreadCount = useUnreadCount(workspaceId).data;
  // 行為者の名前を出すためだけに使うので、削除済みのサービスアカウントも含める
  const members = withDeletedServiceAccounts(
    useMembers(workspaceId).data ?? [],
    useServiceAccounts(workspaceId).data ?? [],
  );
  // 通知はプロジェクトを持たないので、ワークスペースの層に無いルールは ID で 1 つずつ引く
  const ruleName = useRuleNames(workspaceId, undefined, ruleIdsOf(query.data?.pages.flat() ?? []));
  // 既読・未読に戻す・スヌーズ・まとめて既読は別々の mutation
  const markRead = useSetNotificationRead(workspaceId);
  const markUnread = useSetNotificationRead(workspaceId);
  const snooze = useSnoozeNotification(workspaceId);
  const readAll = useReadAllNotifications(workspaceId);

  const taskHref = (n: Notification) => `/w/${workspaceId}/tasks/${n.taskKey}`;
  const open = (n: Notification) => {
    // 開いたら既読にする(スマホで詳細へ移るときも)。選んだ後の「未読に戻す」を打ち消さないよう、選んだときだけ送る
    if (!n.read) markRead.mutate({ id: n.id, read: true });
    if (narrow) onNavigate(taskHref(n));
    else setSelected({ id: n.id, taskKey: n.taskKey });
  };

  // 一覧の下の端が見えているところから LOAD_MORE_PX 以内なら続きを取る
  const listRef = useRef<HTMLElement>(null);
  const { data, hasNextPage, isFetchingNextPage, isFetchNextPageError, fetchNextPage } = query;
  const loadMoreIfNearEnd = useCallback(() => {
    const el = listRef.current;
    if (el === null || el.scrollTop + el.clientHeight < el.scrollHeight - LOAD_MORE_PX) return;
    if (hasNextPage && !isFetchingNextPage && !isFetchNextPageError) void fetchNextPage();
  }, [hasNextPage, isFetchingNextPage, isFetchNextPageError, fetchNextPage]);
  // 取った分が画面の高さを埋めないとスクロールが起きないので、取り終えるたびにも確かめる
  useEffect(() => {
    if (data !== undefined) loadMoreIfNearEnd();
  }, [data, loadMoreIfNearEnd]);

  // 2 つの欄の relative は Shell の main と同じ理由(中の sr-only が欄のスクロールを抜けて外側を伸ばさないように)
  return (
    <div className="flex h-full min-h-0 bg-surface">
      <section
        ref={listRef}
        aria-label="通知の一覧"
        onScroll={loadMoreIfNearEnd}
        className="relative flex min-h-0 w-full flex-col overflow-y-auto min-[840px]:w-104 min-[840px]:shrink-0 min-[840px]:border-r min-[840px]:border-line"
      >
        <header className="sticky top-0 z-10 flex flex-col gap-3 border-b border-line bg-surface px-4 pt-4 pb-3">
          <div className="flex items-center gap-2">
            <h1 className="m-0 text-lg font-semibold">Inbox</h1>
            {unreadCount !== undefined && unreadCount > 0 && (
              <span className="text-xs text-ink-sub tabular-nums">未読 {unreadCount}</span>
            )}
            <span className="flex-1" />
            <Button variant="secondary" size="sm" loading={readAll.isPending} onClick={() => readAll.mutate()}>
              <CheckCheck aria-hidden="true" className="size-3.5" strokeWidth={2} />
              まとめて既読
            </Button>
          </div>
          <SegmentedControl label="絞り込み" items={filters} value={filter} onChange={(v) => setFilter(v as Filter)} />
        </header>
        <NotificationList
          query={query}
          filter={filter}
          members={members}
          ruleName={ruleName}
          selectedId={narrow ? undefined : selected?.id}
          taskHref={taskHref}
          onOpen={open}
          onSetRead={(n, read) => (read ? markRead : markUnread).mutate({ id: n.id, read })}
          onSnooze={(n, until) => snooze.mutate({ id: n.id, until })}
        />
      </section>
      {!narrow && (
        <section aria-label="選んだ通知のタスク" className="relative min-h-0 min-w-0 flex-1 overflow-y-auto">
          {selected === null ? (
            <div className="p-6">
              <EmptyState title="通知を選ぶと、ここにタスクが出ます" />
            </div>
          ) : (
            <TaskPage workspaceId={workspaceId} taskKey={selected.taskKey} onNavigate={onNavigate} compact />
          )}
        </section>
      )}
    </div>
  );
}

const emptyDescriptions: Record<Filter, string> = {
  all: "メンション・割り当て・購読しているタスクの変化がここに届きます",
  unread: "未読の通知はありません",
  waiting: "確認を待っているものはありません",
  snoozed: "スヌーズ中の通知はありません",
};

function NotificationList({
  query,
  filter,
  members,
  ruleName,
  selectedId,
  taskHref,
  onOpen,
  onSetRead,
  onSnooze,
}: {
  query: ReturnType<typeof useNotifications>;
  filter: Filter;
  members: Member[];
  ruleName: RuleNames;
  selectedId: string | undefined;
  taskHref: (n: Notification) => string;
  onOpen: (n: Notification) => void;
  onSetRead: (n: Notification, read: boolean) => void;
  onSnooze: (n: Notification, until: string) => void;
}) {
  const idPrefix = useId();
  if (query.data === undefined) {
    if (query.isError) {
      return (
        <ErrorState
          message="通知を読み込めませんでした"
          onRetry={() => void query.refetch()}
          retrying={query.isFetching}
        />
      );
    }
    return (
      <div className="flex justify-center p-6 text-ink-sub">
        <Spinner />
      </div>
    );
  }
  const notifications = query.data.pages.flat();
  if (notifications.length === 0) {
    return (
      <div className="p-4">
        <EmptyState title="通知はありません" description={emptyDescriptions[filter]} />
      </div>
    );
  }
  return (
    <div className="pb-4">
      {dayGroups(notifications, new Date()).map((g, i) => (
        <div key={g.label}>
          <InboxDayHeading id={`${idPrefix}-${i}`}>{g.label}</InboxDayHeading>
          <ul aria-labelledby={`${idPrefix}-${i}`} className="m-0 list-none p-0">
            {g.items.map(({ n, time }) => (
              <NotificationRow
                key={n.id}
                notification={n}
                actorName={actorName(n.actor, members, ruleName)}
                href={taskHref(n)}
                time={time}
                selected={n.id === selectedId}
                onOpen={(e) => spaClick(e, () => onOpen(n))}
                onSetRead={(read) => onSetRead(n, read)}
                onSnooze={(until) => onSnooze(n, until)}
              />
            ))}
          </ul>
        </div>
      ))}
      {query.isFetchingNextPage && (
        <div className="flex justify-center p-4 text-ink-sub">
          <Spinner />
        </div>
      )}
      {query.isFetchNextPageError && (
        <ErrorState
          message="続きの通知を読み込めませんでした"
          onRetry={() => void query.fetchNextPage()}
          retrying={query.isFetchingNextPage}
        />
      )}
    </div>
  );
}
