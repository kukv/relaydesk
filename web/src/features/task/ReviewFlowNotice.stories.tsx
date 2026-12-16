import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { ReviewFlowNotice } from "./ReviewFlowNotice";
import type { ReviewFlow } from "./useReviewFlows";

const flow: ReviewFlow = { id: "f1", phase: "waiting_ci", round: 1, manual: false, pullRequests: [] };
const pr = (number: number, dropReason?: ReviewFlow["pullRequests"][number]["dropReason"], lines?: number) => ({
  repository: "your-org/web",
  number,
  url: `https://github.com/your-org/web/pull/${number}`,
  mustFix: 0,
  optional: 0,
  dropReason,
  lines,
});

const meta: Meta<typeof ReviewFlowNotice> = {
  title: "features/ReviewFlowNotice",
  component: ReviewFlowNotice,
  args: { workspaceId: sampleWorkspace.id, taskId: "t1", canEdit: true, maxLines: 1000 },
  decorators: [withApi({ POST: { "/api/workspaces/{workspaceId}/agent-review-flows/{flowId}/cancel": fn(() => ({})) } })],
};
export default meta;

type Story = StoryObj<typeof ReviewFlowNotice>;

export const CIを待っている: Story = { args: { flows: [flow] } };
export const レビューの順番を待っている: Story = { args: { flows: [{ ...flow, phase: "waiting_review" }] } };
export const 修正の順番を待っている: Story = { args: { flows: [{ ...flow, phase: "waiting_fix", round: 1 }] } };
export const 閲覧のみ: Story = { args: { flows: [flow], canEdit: false } };
export const PRが閉じられた: Story = {
  args: { flows: [{ ...flow, phase: "ended", endReason: "no_pull_request", pullRequests: [pr(12, "closed")] }] },
};
export const 外した理由あり: Story = {
  args: {
    flows: [
      {
        ...flow,
        phase: "ended",
        endReason: "no_pull_request",
        pullRequests: [pr(12, "too_large", 12345), pr(13, "ci_failed"), pr(14, "one_per_repository")],
      },
    ],
  },
};
export const エージェントが消えた: Story = {
  args: { flows: [{ ...flow, phase: "ended", endReason: "agent_gone", pullRequests: [pr(12, "not_reviewed")] }] },
};
