import type { Meta, StoryObj } from "@storybook/react-vite";
import { BoardCard, BoardColumn, BoardInsertLine } from "./Board";
import { GroupHeading } from "./GroupHeading";
import { StatusIcon } from "./StatusIcon";

const meta: Meta<typeof BoardColumn> = { title: "ui/Board", component: BoardColumn };
export default meta;

const card = (title: string) => (
  <>
    <span className="text-2xs text-ink-sub">WEB-1</span>
    <span className="font-medium">{title}</span>
  </>
);

export const 状態: StoryObj<typeof BoardColumn> = {
  render: () => (
    <div className="flex items-start gap-3 bg-ground p-6">
      <BoardColumn
        label="ToDo"
        heading={<GroupHeading icon={<StatusIcon category="not_started" color="#64748b" size={14} />} label="ToDo" count={1} />}
      >
        <BoardCard href="#">{card("通常のカード")}</BoardCard>
        <BoardInsertLine />
        <BoardCard variant="lifted" aria-hidden="true">
          {card("ドラッグ中のカード")}
        </BoardCard>
      </BoardColumn>
      <BoardColumn
        label="In Progress"
        heading={<GroupHeading icon={<StatusIcon category="in_progress" color="#2563eb" size={14} />} label="In Progress" count={1} />}
      >
        <BoardCard href="#" variant="placeholder">
          {card("元の位置")}
        </BoardCard>
      </BoardColumn>
      <BoardColumn label="空の列" heading={<GroupHeading label="空の列" count={0} />} />
    </div>
  ),
};
