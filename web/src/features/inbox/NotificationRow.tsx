import {
  AlarmClock,
  AtSign,
  Check,
  CircleDot,
  Mail,
  MessageSquare,
  MessageSquareMore,
  UserPlus,
  Users,
} from "lucide-react";
import type { MouseEvent } from "react";
import { Avatar, type AvatarKind } from "../../ui/Avatar";
import { IconButton } from "../../ui/IconButton";
import { InboxRow, InboxRowEvent, InboxRowTask } from "../../ui/Inbox";
import { Menu } from "../../ui/Menu";
import { snoozeChoices } from "./snooze";
import { notificationText, type Notification } from "./useNotifications";

const kindIcons = {
  mentioned: AtSign,
  team_mentioned: Users,
  assigned: UserPlus,
  status_changed: CircleDot,
  commented: MessageSquare,
  agent_question: MessageSquareMore,
} satisfies Record<Notification["kind"], unknown>;

// 行為者の印。ルールはルールの印、GitHub 連携と人は人のアバター
const avatarKind = (kind: Notification["actor"]["kind"]): AvatarKind =>
  kind === "agent" || kind === "rule" ? kind : "user";

// スマホでは行の操作のボタンもタップ対象 44px にする
const actionClass = "max-[839px]:size-11";

type Props = {
  notification: Notification;
  actorName: string;
  href: string;
  time: string;
  selected: boolean;
  onOpen: (e: MouseEvent<HTMLAnchorElement>) => void;
  onSetRead: (read: boolean) => void;
  onSnooze: (until: string) => void;
};

// 受信箱の通知の 1 行。リンクを選ぶとタスクを開き、右に 既読にする(未読に戻す)とスヌーズ
export function NotificationRow({
  notification: n,
  actorName,
  href,
  time,
  selected,
  onOpen,
  onSetRead,
  onSnooze,
}: Props) {
  const Icon = kindIcons[n.kind];
  const unread = !n.read;
  // 選んだ時刻から選択肢を作り直す(画面を開いたままでも「1 時間後」が過去にならないように)
  const snoozeItems = snoozeChoices(new Date()).map((c, i) => ({
    label: c.label,
    onSelect: () => onSnooze(snoozeChoices(new Date())[i].until),
  }));
  return (
    <InboxRow
      href={href}
      onClick={onOpen}
      selected={selected}
      unread={unread}
      avatar={<Avatar kind={avatarKind(n.actor.kind)} name={actorName} />}
      time={time}
      actions={
        <>
          <IconButton
            size="sm"
            label={unread ? "既読にする" : "未読に戻す"}
            className={actionClass}
            onClick={() => onSetRead(unread)}
            icon={
              unread ? (
                <Check aria-hidden="true" className="size-3.5" strokeWidth={2} />
              ) : (
                <Mail aria-hidden="true" className="size-3.5" strokeWidth={2} />
              )
            }
          />
          <Menu
            trigger={
              <IconButton
                size="sm"
                label="スヌーズ"
                className={actionClass}
                icon={<AlarmClock aria-hidden="true" className="size-3.5" strokeWidth={2} />}
              />
            }
            items={snoozeItems}
          />
        </>
      }
    >
      <InboxRowEvent icon={<Icon className="size-3.5" strokeWidth={2} />} unread={unread}>
        {actorName} が{notificationText(n)}
      </InboxRowEvent>
      <InboxRowTask taskKey={n.taskKey} title={n.taskTitle} unread={unread} />
    </InboxRow>
  );
}
