import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import {
  sampleLabels,
  sampleMembers,
  sampleMilestones,
  sampleProperties,
  sampleStatuses,
  sampleTeams,
} from "../../testing/samples";
import { TaskFilterBar, type FilterDefinitions } from "./TaskFilterBar";
import { defaultViewState, type ViewState } from "./view";

const [priority, estimate] = sampleProperties;

const defs: FilterDefinitions = {
  statuses: sampleStatuses,
  members: sampleMembers,
  teams: sampleTeams,
  labels: sampleLabels,
  milestones: sampleMilestones,
  properties: [priority, estimate],
};

// 状態を持って操作を試せるようにする(画面では URL の search が持つ)
function Demo({ initial, canCreate = true }: { initial: Partial<ViewState>; canCreate?: boolean }) {
  const [state, setState] = useState<ViewState>({ ...defaultViewState, ...initial });
  return (
    <div className="bg-ground p-6">
      <TaskFilterBar state={state} defs={defs} onChange={setState} onCreate={canCreate ? () => {} : undefined} />
    </div>
  );
}

const meta: Meta<typeof Demo> = { title: "features/TaskFilterBar", component: Demo };
export default meta;

type Story = StoryObj<typeof Demo>;

export const 通常: Story = { args: { initial: {} } };

export const 絞り込みあり: Story = {
  args: {
    initial: {
      filter: {
        assignees: [sampleMembers[0].principal.id],
        statusIds: [sampleStatuses[2].id, sampleStatuses[3].id],
        properties: { [priority.id]: [priority.options[0].id, priority.options[3].id] },
      },
    },
  },
};

export const サブタスクを隠す: Story = { args: { initial: { filter: { hideSubtasks: true } } } };

export const ボード: Story = { args: { initial: { view: "board", board: priority.id } } };

// タスクを作れないロール(viewer)には「新規タスク」を出さない
export const 閲覧のみ: Story = { args: { initial: {}, canCreate: false } };

// スマホ(見本 A-mobile): 表示切り替えと「絞り込みと表示」のボタン。絞り込みの追加とグループ・並べ替えはダイアログ
export const スマホ: Story = {
  args: { initial: { filter: { statusIds: [sampleStatuses[2].id] } }, canCreate: false },
  globals: { viewport: { value: "mobile", isRotated: false } },
};
