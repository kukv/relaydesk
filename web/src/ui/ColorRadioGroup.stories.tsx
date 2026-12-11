import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { ColorRadioGroup } from "./ColorRadioGroup";

const meta: Meta<typeof ColorRadioGroup> = { title: "ui/ColorRadioGroup", component: ColorRadioGroup };
export default meta;

function Demo() {
  const [value, setValue] = useState("#2563EB");
  return (
    <div className="p-6">
      <ColorRadioGroup
        label="色"
        choices={[
          { value: "#64748B", name: "グレー" },
          { value: "#2563EB", name: "青" },
          { value: "#16A34A", name: "緑" },
          { value: "#DC2626", name: "赤" },
        ]}
        value={value}
        onChange={setValue}
      />
    </div>
  );
}

export const Default: StoryObj<typeof ColorRadioGroup> = { render: () => <Demo /> };
