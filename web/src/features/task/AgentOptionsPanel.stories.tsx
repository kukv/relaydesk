import type { Meta, StoryObj } from "@storybook/react-vite";
import { sampleAgents } from "../../testing/samples";
import type { AgentOptionRow } from "./agentOptions";
import { AgentOptionsPanel } from "./AgentOptionsPanel";

const [coder, reviewer] = sampleAgents;
const coderRow: AgentOptionRow = {
  agentId: coder.id,
  name: coder.name,
  model: coder.model,
  effort: coder.effort,
  mode: "edit",
  locked: false,
  loading: false,
  changed: false,
};
const reviewerRow: AgentOptionRow = {
  agentId: reviewer.id,
  name: reviewer.name,
  model: "claude-haiku-5-5",
  effort: "low",
  mode: "explore",
  locked: false,
  loading: false,
  changed: true,
};

const meta: Meta<typeof AgentOptionsPanel> = {
  title: "features/AgentOptionsPanel",
  component: AgentOptionsPanel,
  args: { onChange: () => {}, onReset: () => {} },
  decorators: [(Story) => <div className="max-w-2xl rounded-card border border-line bg-surface">{Story()}</div>],
};
export default meta;

type Story = StoryObj<typeof AgentOptionsPanel>;

// 1 体をメンションした(既定のまま)
export const 一体: Story = { args: { rows: [coderRow] } };

// 2 体をメンションし、片方を変えた(「変更」と「既定に戻す」、Explore の案内)
export const 二体: Story = { args: { rows: [coderRow, reviewerRow] } };

// 実行中の run があるエージェントは、その run の値で変えられない
export const 実行中: Story = {
  args: { rows: [{ ...coderRow, model: "claude-sonnet-5-5", effort: "medium", locked: true }, reviewerRow] },
};

// 設定で決めたレビュー役の行(既定のモードが「レビュー」。そのままなら「変更」は出ない)
export const レビュー役: Story = { args: { rows: [{ ...coderRow, mode: "review" }] } };
