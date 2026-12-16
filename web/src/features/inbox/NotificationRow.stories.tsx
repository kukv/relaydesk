import type { Meta, StoryObj } from "@storybook/react-vite";
import { sampleNotifications } from "../../testing/samples";
import { NotificationRow } from "./NotificationRow";

const [mentioned, commented, assigned, snoozed] = sampleNotifications;

const meta: Meta<typeof NotificationRow> = { title: "features/NotificationRow", component: NotificationRow };
export default meta;

const noop = () => {};

// 種類ごとの文 × 未読 / 既読 / 選んだ行
export const 種類と状態: StoryObj<typeof NotificationRow> = {
  render: () => (
    <ul className="m-0 w-104 list-none bg-surface p-0">
      <NotificationRow
        notification={mentioned}
        actorName="鈴木 一郎"
        href="#"
        time="10:42"
        selected
        onOpen={noop}
        onSetRead={noop}
        onSnooze={noop}
      />
      <NotificationRow
        notification={{ ...mentioned, id: "x1", kind: "team_mentioned" }}
        actorName="鈴木 一郎"
        href="#"
        time="09:15"
        selected={false}
        onOpen={noop}
        onSetRead={noop}
        onSnooze={noop}
      />
      <NotificationRow
        notification={{
          ...mentioned,
          id: "x4",
          kind: "agent_question",
          actor: { kind: "agent", principal: { kind: "agent", id: "a1" } },
        }}
        actorName="coder"
        href="#"
        time="09:40"
        selected={false}
        onOpen={noop}
        onSetRead={noop}
        onSnooze={noop}
      />
      <NotificationRow
        notification={assigned}
        actorName="鈴木 一郎"
        href="#"
        time="08:30"
        selected={false}
        onOpen={noop}
        onSetRead={noop}
        onSnooze={noop}
      />
      <NotificationRow
        notification={snoozed}
        actorName="鈴木 一郎"
        href="#"
        time="17:02"
        selected={false}
        onOpen={noop}
        onSetRead={noop}
        onSnooze={noop}
      />
      <NotificationRow
        notification={{ ...commented, read: true }}
        actorName="鈴木 一郎"
        href="#"
        time="12/9"
        selected={false}
        onOpen={noop}
        onSetRead={noop}
        onSnooze={noop}
      />
      <NotificationRow
        notification={{
          ...commented,
          id: "x2",
          actor: { kind: "agent", principal: { kind: "agent", id: "a1" } },
          read: true,
        }}
        actorName="coder"
        href="#"
        time="12/8"
        selected={false}
        onOpen={noop}
        onSetRead={noop}
        onSnooze={noop}
      />
      <NotificationRow
        notification={{ ...assigned, id: "x3", actor: { kind: "rule", ruleId: "r1" } }}
        actorName="ルール「親タスクがキャンセルされたら子タスクもキャンセルにする」"
        href="#"
        time="12/7"
        selected={false}
        onOpen={noop}
        onSetRead={noop}
        onSnooze={noop}
      />
    </ul>
  ),
};
