import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { Checkbox } from "./Checkbox";

const meta: Meta<typeof Checkbox> = { title: "ui/Checkbox", component: Checkbox };
export default meta;

function Demo() {
  const [a, setA] = useState(true);
  const [b, setB] = useState(false);
  return (
    <div className="flex flex-col gap-2 p-6">
      <Checkbox label="完了したタスクも表示する" checked={a} onCheckedChange={setA} />
      <Checkbox label="子タスクをまとめて動かす" checked={b} onCheckedChange={setB} />
      <Checkbox label="一部だけ選んでいる(不定)" checked="indeterminate" onCheckedChange={() => {}} />
      <Checkbox label="無効" checked disabled onCheckedChange={() => {}} />
    </div>
  );
}

export const States: StoryObj<typeof Checkbox> = { render: () => <Demo /> };
