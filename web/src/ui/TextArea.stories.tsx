import type { Meta, StoryObj } from "@storybook/react-vite";
import { TextArea } from "./TextArea";

const meta: Meta<typeof TextArea> = { title: "ui/TextArea", component: TextArea };
export default meta;

export const States: StoryObj<typeof TextArea> = {
  render: () => (
    <div className="flex w-96 flex-col gap-3 p-6">
      <TextArea label="説明" defaultValue="画像と PDF は一覧から開かずに確認したい。" />
      <TextArea label="コメント" placeholder="コメントを書く" rows={2} />
      <TextArea label="本文" defaultValue="" error="本文を入力してください" />
    </div>
  ),
};
