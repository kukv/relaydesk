import type { Meta, StoryObj } from "@storybook/react-vite";
import { TextField } from "./TextField";

const meta: Meta<typeof TextField> = { title: "ui/TextField", component: TextField };
export default meta;

export const States: StoryObj<typeof TextField> = {
  render: () => (
    <div className="flex w-80 flex-col gap-3 p-6">
      <TextField label="タイトル" defaultValue="ログイン画面の文言を直す" />
      <TextField label="キー" defaultValue="TM" hint="英大文字 2〜5 文字" />
      <TextField label="見積もり" defaultValue="abc" error="数値で入力してください" />
      <TextField label="作成者" defaultValue="田中" disabled />
      <TextField label="検索" placeholder="タスクを探す" />
    </div>
  ),
};
