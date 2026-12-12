import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { ColorChoices } from "./ColorChoices";

const meta: Meta<typeof ColorChoices> = { title: "features/ColorChoices", component: ColorChoices };
export default meta;

function Demo({ initial }: { initial: string }) {
  const [value, setValue] = useState(initial);
  return (
    <div className="p-6">
      <ColorChoices value={value} onChange={setValue} />
    </div>
  );
}

export const 十六色: StoryObj<typeof ColorChoices> = { render: () => <Demo initial="#dc2626" /> };

// 今の色が 16 色に無い
export const 今の色: StoryObj<typeof ColorChoices> = { render: () => <Demo initial="#123456" /> };
