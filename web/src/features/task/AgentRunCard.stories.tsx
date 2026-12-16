import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { sampleAgentRuns, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { AgentRunCard } from "./AgentRunCard";

const [completed, running, failed, canceled] = sampleAgentRuns;

const meta: Meta<typeof AgentRunCard> = {
  title: "features/AgentRunCard",
  component: AgentRunCard,
  args: { workspaceId: sampleWorkspace.id, taskId: "t1", requesterName: "佐藤 花子", canEdit: true },
  decorators: [withApi({ POST: { "/api/workspaces/{workspaceId}/agent-runs/{runId}/cancel": fn(() => ({})) } })],
};
export default meta;

type Story = StoryObj<typeof AgentRunCard>;

export const 実行中: Story = { args: { run: running } };
export const 確認待ち: Story = { args: { run: { ...running, state: "waiting_reply" }, onShowQuestion: fn() } };
export const 確認待ち質問が見えない: Story = { args: { run: { ...running, state: "waiting_reply" } } };
export const 承認待ち: Story = {
  args: {
    run: {
      ...running,
      state: "waiting_reply",
      questions: [{ commentId: "c1", options: [], waiting: true, proposal: { subtasks: [], createdTaskIds: [] } }],
    },
    onShowQuestion: fn(),
  },
};
export const 完了: Story = { args: { run: completed } };
export const 失敗: Story = { args: { run: failed } };
export const 中止: Story = { args: { run: canceled } };
export const 要約が多い: Story = {
  args: {
    run: {
      ...completed,
      steps: Array.from({ length: 8 }, (_, i) => ({
        at: `2026-12-11T09:0${i}:00Z`,
        tool: "read_file",
        summary: `ファイル ${i + 1} を読んだ`,
        isError: i === 7,
      })),
    },
  },
};
export const 消えたエージェント: Story = { args: { run: { ...completed, agent: undefined } } };
export const 閲覧のみ: Story = { args: { run: running, canEdit: false } };
export const 自動レビュー: Story = {
  args: { run: { ...completed, mode: "review", origin: "auto_review", review: { mustFix: 3, optional: 1 } } },
};
export const レビューの指摘を直す: Story = { args: { run: { ...completed, origin: "review_findings" } } };
export const レビューできなかった: Story = {
  args: { run: { ...canceled, mode: "review", origin: "auto_review", endReason: "review_unavailable" } },
};
