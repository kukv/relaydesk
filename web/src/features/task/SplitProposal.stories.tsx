import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { sampleAgentRuns, sampleComments, sampleMembers, sampleTasks, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { taskRoutes } from "../../testing/taskRoutes";
import { SplitProposal, type ProposalQuestion } from "./SplitProposal";

const waiting: ProposalQuestion = {
  commentId: sampleComments[0].id,
  options: [],
  waiting: true,
  proposal: {
    subtasks: [
      { title: "一覧の絞り込みの API を足す", body: "ステータスと担当者で絞り込めるようにする。\n\n- 条件は AND\n- 上限は 100 件", after: [] },
      { title: "一覧の画面に絞り込みを出す", body: "API の条件を `TaskFilterBar` から渡す。", after: [1] },
      { title: "使い方を説明に書く", body: "絞り込みの条件と例を書く。", after: [1, 2] },
    ],
    createdTaskIds: [],
  },
};

const { routes } = taskRoutes();

const meta: Meta<typeof SplitProposal> = {
  title: "features/SplitProposal",
  component: SplitProposal,
  args: {
    workspaceId: sampleWorkspace.id,
    taskId: sampleTasks[1].id,
    runId: sampleAgentRuns[1].id,
    question: waiting,
    members: sampleMembers,
    canEdit: true,
    onNavigate: fn(),
  },
  decorators: [
    withApi({
      ...routes,
      POST: { "/api/workspaces/{workspaceId}/agent-runs/{runId}/approve-proposal": fn(() => ({})) },
    }),
    (Story) => <div className="max-w-2xl bg-surface p-6">{Story()}</div>,
  ],
};
export default meta;

type Story = StoryObj<typeof SplitProposal>;

export const 待っている: Story = {};

export const 編集できない: Story = { args: { canEdit: false } };

export const 承認の後: Story = {
  args: {
    question: {
      ...waiting,
      waiting: false,
      proposal: {
        ...waiting.proposal,
        approvedBy: sampleMembers[0].principal.id,
        createdTaskIds: [sampleTasks[2].id, sampleTasks[3].id, sampleTasks[4].id],
      },
    },
  },
};

// 返信で提案が作り直された・run が中止された
export const 使われなかった: Story = { args: { question: { ...waiting, waiting: false } } };
