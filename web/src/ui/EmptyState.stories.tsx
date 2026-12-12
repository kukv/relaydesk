import type { Meta, StoryObj } from "@storybook/react-vite";
import { CircleCheck } from "lucide-react";
import { Button } from "./Button";
import { EmptyState } from "./EmptyState";

const meta: Meta<typeof EmptyState> = { title: "ui/EmptyState", component: EmptyState };
export default meta;

export const WithAction: StoryObj<typeof EmptyState> = {
  render: () => (
    <div className="w-96 p-6">
      <EmptyState
        icon={<CircleCheck aria-hidden="true" className="size-7" strokeWidth={1.6} />}
        title="担当のタスクはありません"
        description="絞り込みを外すか、新しいタスクを作ってください。"
        action={
          <Button variant="primary" size="sm">
            新規タスク
          </Button>
        }
      />
    </div>
  ),
};

export const TitleOnly: StoryObj<typeof EmptyState> = {
  render: () => (
    <div className="w-96 p-6">
      <EmptyState title="通知はありません" />
    </div>
  ),
};
