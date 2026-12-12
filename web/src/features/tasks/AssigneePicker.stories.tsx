import type { Meta, StoryObj } from "@storybook/react-vite";
import { sampleMembers, sampleTeams } from "../../testing/samples";
import { AssigneePicker } from "./AssigneePicker";

const [hanako] = sampleMembers;

const meta: Meta<typeof AssigneePicker> = {
  title: "features/AssigneePicker",
  component: AssigneePicker,
  args: {
    initial: [{ kind: "user", id: hanako.principal.id }],
    members: sampleMembers,
    teams: sampleTeams,
    onChange: () => {},
  },
};
export default meta;

type Story = StoryObj<typeof AssigneePicker>;

export const 通常: Story = {};

export const 未割り当て: Story = { args: { initial: [] } };

// ワークスペースを外れた人が担当者に残っている。選んだ状態で出し、外すことだけできる
export const 外れた担当者あり: Story = {
  args: {
    initial: [
      { kind: "user", id: "00000000-0000-4000-8000-0000000009ff" },
      { kind: "user", id: hanako.principal.id },
    ],
  },
};
