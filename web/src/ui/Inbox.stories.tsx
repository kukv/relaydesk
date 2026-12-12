import type { Meta, StoryObj } from "@storybook/react-vite";
import { AtSign, Check, MessageSquare } from "lucide-react";
import { Avatar } from "./Avatar";
import { IconButton } from "./IconButton";
import { InboxDayHeading, InboxRow, InboxRowEvent, InboxRowTask } from "./Inbox";

const meta: Meta<typeof InboxRow> = { title: "ui/Inbox", component: InboxRow };
export default meta;

const noop = () => {};
const read = <IconButton size="sm" label="既読にする" icon={<Check aria-hidden="true" className="size-3.5" />} />;

// 未読 / 既読 / 選んだ行
export const Rows: StoryObj<typeof InboxRow> = {
  render: () => (
    <div className="w-104 bg-surface">
      <InboxDayHeading id="today">今日</InboxDayHeading>
      <ul aria-labelledby="today" className="m-0 list-none p-0">
        <InboxRow
          href="#"
          onClick={noop}
          selected
          unread
          avatar={<Avatar kind="user" name="佐藤 花子" />}
          time="10:42"
          actions={read}
        >
          <InboxRowEvent icon={<AtSign className="size-3.5" />} unread>
            佐藤 花子 があなたをメンションしました
          </InboxRowEvent>
          <InboxRowTask taskKey="TM-47" title="メンション候補に非公開プロジェクトの人が出る" unread />
        </InboxRow>
        <InboxRow
          href="#"
          onClick={noop}
          selected={false}
          unread
          avatar={<Avatar kind="agent" name="coder" />}
          time="09:15"
          actions={read}
        >
          <InboxRowEvent icon={<MessageSquare className="size-3.5" />} unread>
            coder がコメントしました
          </InboxRowEvent>
          <InboxRowTask taskKey="TM-42" title="ワークスペースごとのカスタムプロパティ" unread />
        </InboxRow>
      </ul>
      <InboxDayHeading id="older">それ以前</InboxDayHeading>
      <ul aria-labelledby="older" className="m-0 list-none p-0">
        <InboxRow
          href="#"
          onClick={noop}
          selected={false}
          unread={false}
          avatar={<Avatar kind="user" name="鈴木 一郎" />}
          time="12/8"
          actions={null}
        >
          <InboxRowEvent icon={<MessageSquare className="size-3.5" />} unread={false}>
            鈴木 一郎 がコメントしました
          </InboxRowEvent>
          <InboxRowTask taskKey="TM-51" title="ステータス分類と既定のワークフロー" unread={false} />
        </InboxRow>
      </ul>
    </div>
  ),
};
