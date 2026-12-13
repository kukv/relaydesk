import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { ColorDot } from "./ColorDot";
import { Select } from "./Select";

const meta: Meta<typeof Select> = { title: "ui/Select", component: Select };
export default meta;

const milestones = [
  { value: "m1", label: "M1 基盤" },
  { value: "m2", label: "M2 画面" },
  { value: "m3", label: "M3 公開", disabled: true },
  { value: "m4", label: "M4 とても長いマイルストーンの名前がここに入っても、選択肢は 1 行で省略される" },
];

const statuses = [
  { value: "todo", label: <span className="inline-flex items-center gap-2"><ColorDot color="#64748B" />ToDo</span> },
  { value: "doing", label: <span className="inline-flex items-center gap-2"><ColorDot color="#2563EB" />実装中</span> },
];

function Demo() {
  const [milestone, setMilestone] = useState<string | undefined>("m1");
  const [status, setStatus] = useState<string | undefined>(undefined);
  return (
    <div className="flex w-72 flex-col gap-3 p-6">
      <Select label="マイルストーン" value={milestone} onValueChange={setMilestone} options={milestones} />
      <Select label="ステータス" value={status} onValueChange={setStatus} options={statuses} placeholder="選んでください" />
      <Select label="優先度" value={undefined} onValueChange={() => {}} options={[]} placeholder="選んでください" error="優先度を選んでください" />
      <Select label="無効" value="m1" onValueChange={() => {}} options={milestones} disabled />
    </div>
  );
}

export const States: StoryObj<typeof Select> = { render: () => <Demo /> };
