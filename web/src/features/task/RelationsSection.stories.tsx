import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute } from "../../testing/fakeApi";
import { sampleMembers, sampleStatuses, sampleTasks, sampleTeams, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { taskRoutes } from "../../testing/taskRoutes";
import { RelationsSection } from "./RelationsSection";

const [task1, task2, , task4, task5] = sampleTasks;
const relations = [
  { id: "r1", kind: "blocks" as const, direction: "outgoing" as const, taskId: task4.id },
  { id: "r2", kind: "blocks" as const, direction: "incoming" as const, taskId: task1.id },
  { id: "r3", kind: "related" as const, direction: "outgoing" as const, taskId: task5.id },
  { id: "r4", kind: "cloned" as const, direction: "outgoing" as const, taskId: task1.id },
];

const meta: Meta<typeof RelationsSection> = {
  title: "features/RelationsSection",
  component: RelationsSection,
  args: {
    workspaceId: sampleWorkspace.id,
    task: task2,
    statuses: sampleStatuses,
    members: sampleMembers,
    teams: sampleTeams,
    canEdit: true,
    onNavigate: () => {},
  },
  decorators: [(Story) => <div className="flex max-w-2xl flex-col gap-5 bg-surface p-6">{Story()}</div>],
};
export default meta;

type Story = StoryObj<typeof RelationsSection>;

export const 通常: Story = { decorators: [withApi(taskRoutes({ relations }).routes)] };

// 長いキーが混ざっても、キーは折り返さず、どの行のタイトルも同じ位置から始まる
const longKeyTask = { ...task5, id: "00000000-0000-4000-8000-0000000010ff", key: "LONGPROJECT-1234" };
export const 長いキー: Story = {
  decorators: [
    withApi(
      taskRoutes({
        tasks: [...sampleTasks, longKeyTask],
        relations: [...relations, { id: "r5", kind: "related" as const, direction: "incoming" as const, taskId: longKeyTask.id }],
      }).routes,
    ),
  ],
};

// 相手のタスクが見られない(404)。その旨を出し、外すことはできる
export const 相手が見られない: Story = {
  decorators: [
    withApi(
      taskRoutes({
        relations: [
          ...relations,
          { id: "r6", kind: "related" as const, direction: "outgoing" as const, taskId: "00000000-0000-4000-8000-0000000010fe" },
        ],
      }).routes,
    ),
  ],
};

// 関連が無ければ何も描かない
export const 空: Story = { decorators: [withApi(taskRoutes().routes)] };

export const 閲覧のみ: Story = { args: { canEdit: false }, decorators: [withApi(taskRoutes({ relations }).routes)] };

const failing = taskRoutes().routes;
export const 読み込み失敗: Story = {
  decorators: [
    withApi({ ...failing, GET: { ...failing.GET, "/api/workspaces/{workspaceId}/tasks/{taskId}/relations": failingRoute } }),
  ],
};
