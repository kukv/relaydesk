import type { Meta, StoryObj } from "@storybook/react-vite";
import { ErrorState } from "./ErrorState";

const meta: Meta<typeof ErrorState> = { title: "ui/ErrorState", component: ErrorState };
export default meta;

export const Default: StoryObj<typeof ErrorState> = {
  render: () => <ErrorState message="タスクを読み込めませんでした。再試行してください。" onRetry={() => {}} />,
};

export const Retrying: StoryObj<typeof ErrorState> = {
  render: () => <ErrorState message="タスクを読み込めませんでした。再試行してください。" onRetry={() => {}} retrying />,
};
