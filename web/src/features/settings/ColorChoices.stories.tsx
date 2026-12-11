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

export const 八色: StoryObj<typeof ColorChoices> = { render: () => <Demo initial="#dc2626" /> };

// 今の色が 8 色に無い(既定の Backlog)
export const 今の色: StoryObj<typeof ColorChoices> = { render: () => <Demo initial="#94a3b8" /> };
