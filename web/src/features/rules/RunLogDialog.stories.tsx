import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute, type FakeRoutes } from "../../testing/fakeApi";
import { ruleRoutes } from "../../testing/ruleRoutes";
import { sampleRuleRuns, sampleWorkspace, sampleWorkspaceRules } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { RunLogDialog } from "./RunLogDialog";

const meta: Meta<typeof RunLogDialog> = {
  title: "features/RunLogDialog",
  component: RunLogDialog,
  args: { workspaceId: sampleWorkspace.id, rule: sampleWorkspaceRules[0], onClose: () => {}, onNavigate: () => {} },
};
export default meta;

type Story = StoryObj<typeof RunLogDialog>;

const runs = "/api/workspaces/{workspaceId}/rules/{ruleId}/runs";
const withRuns = (route: FakeRoutes["GET"]): FakeRoutes => ({ GET: { ...ruleRoutes().GET, ...route } });

// 変更した・変更なし・失敗(理由つき)
export const 通常: Story = { decorators: [withApi(ruleRoutes())] };

// 6 種類の結果をすべて並べる
export const 結果の種類: Story = {
  decorators: [
    withApi(
      ruleRoutes({
        runs: (["applied", "no_change", "skipped", "broken", "depth_limit", "failed"] as const).map((outcome, i) => ({
          ...sampleRuleRuns[0],
          id: `run-${i}`,
          outcome,
          detail: outcome === "failed" ? sampleRuleRuns[0].detail : "",
        })),
      }),
    ),
  ],
};

// 51 件: 50 件を出して「さらに表示」
export const 続きあり: Story = {
  decorators: [
    withApi(
      ruleRoutes({
        runs: Array.from({ length: 51 }, (_, i) => ({ ...sampleRuleRuns[2], id: `run-${100 - i}`, taskKey: `WEB-${i + 1}` })),
      }),
    ),
  ],
};

export const 空: Story = { decorators: [withApi(withRuns({ [runs]: () => ({ data: [] }) }))] };

export const 読み込み失敗: Story = { decorators: [withApi(withRuns({ [runs]: failingRoute }))] };
