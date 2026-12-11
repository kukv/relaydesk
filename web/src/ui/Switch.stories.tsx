import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { Switch } from "./Switch";

const meta: Meta<typeof Switch> = { title: "ui/Switch", component: Switch };
export default meta;

function Demo() {
  const [a, setA] = useState(true);
  const [b, setB] = useState(false);
  return (
    <div className="flex flex-col gap-3 p-6">
      <Switch label="ダークモード" checked={a} onCheckedChange={setA} />
      <Switch label="通知" checked={b} onCheckedChange={setB} />
      <Switch label="無効" checked={false} disabled onCheckedChange={() => {}} />
    </div>
  );
}

export const States: StoryObj<typeof Switch> = { render: () => <Demo /> };
