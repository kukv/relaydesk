import type { Meta, StoryObj } from "@storybook/react-vite";
import { ColorDot } from "./ColorDot";

const meta: Meta<typeof ColorDot> = { title: "ui/ColorDot", component: ColorDot };
export default meta;

// 既定の 7 ステータスの色(見本 2 節)。地に近い色でも輪郭で形が見える
const statuses = [
  ["#94A3B8", "Backlog"],
  ["#64748B", "ToDo"],
  ["#2563EB", "実装中"],
  ["#D97706", "レビュー待ち"],
  ["#16A34A", "完了"],
  ["#9CA3AF", "Cancel"],
  ["#FFFFFF", "白(輪郭の確認)"],
] as const;

export const Colors: StoryObj<typeof ColorDot> = {
  render: () => (
    <div className="flex flex-wrap gap-4 p-6">
      {statuses.map(([color, name]) => (
        <span key={name} className="inline-flex items-center gap-1.5">
          <ColorDot color={color} />
          {name}
        </span>
      ))}
      <span className="inline-flex items-center gap-1.5">
        <ColorDot color="#2563EB" size={10} />
        10px
      </span>
    </div>
  ),
};
