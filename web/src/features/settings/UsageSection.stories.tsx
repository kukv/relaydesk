import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute, pendingRoute, type FakeRoute } from "../../testing/fakeApi";
import { sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { sampleUsage, usageRoute } from "../../testing/usageRoute";
import { UsageSection } from "./UsageSection";

const meta: Meta<typeof UsageSection> = {
  title: "features/UsageSection",
  component: UsageSection,
  args: { workspaceId: sampleWorkspace.id, onNavigate: () => {} },
};
export default meta;

type Story = StoryObj<typeof UsageSection>;

const api = (route: FakeRoute) => [withApi({ GET: { "/api/workspaces/{workspaceId}/agent-usage": route } })];

const many: FakeRoute = () => ({
  data: {
    ...sampleUsage,
    tasks: Array.from({ length: 20 }, (_, i) => ({
      taskId: `task-${i}`,
      key: `RELAYDESK-${i + 1}`,
      title: "とても長い題名のタスクは折り返さずに途中で切って数字の列を押し出さないようにする",
      spend: { tokens: 9_000_000_000 - i, runs: 100 },
    })),
  },
});

export const 通常: Story = { decorators: api(usageRoute) };
export const 上位20件と長い題名: Story = { decorators: api(many) };
export const 空: Story = {
  decorators: api(() => ({
    data: { ...sampleUsage, total: { tokens: 0, runs: 0 }, agents: [], tasks: [], otherTasks: { tokens: 0, runs: 0 } },
  })),
};
export const 読み込み中: Story = { decorators: api(pendingRoute) };
export const 読み込み失敗: Story = { decorators: api(failingRoute) };
export const スマホ: Story = {
  globals: { viewport: { value: "mobile", isRotated: false } },
  decorators: api(many),
};
