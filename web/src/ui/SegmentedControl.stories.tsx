import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { SegmentedControl } from "./SegmentedControl";

const meta: Meta<typeof SegmentedControl> = { title: "ui/SegmentedControl", component: SegmentedControl };
export default meta;

function Demo() {
  const [value, setValue] = useState("list");
  return (
    <div className="p-6">
      <SegmentedControl
        label="表示"
        value={value}
        onChange={setValue}
        items={[
          { value: "list", label: "リスト" },
          { value: "board", label: "ボード" },
          { value: "gantt", label: "ガント" },
        ]}
      />
    </div>
  );
}

export const 表示切り替え: StoryObj<typeof SegmentedControl> = { render: () => <Demo /> };
