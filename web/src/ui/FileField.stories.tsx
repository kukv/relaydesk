import type { Meta, StoryObj } from "@storybook/react-vite";
import { FileField } from "./FileField";

const meta: Meta<typeof FileField> = { title: "ui/FileField", component: FileField };
export default meta;

export const States: StoryObj<typeof FileField> = {
  render: () => (
    <div className="flex w-80 flex-col gap-3 p-6">
      <FileField label="秘密鍵" accept=".pem" />
      <FileField label="秘密鍵" accept=".pem" hint="GitHub の App の設定で作った .pem" />
      <FileField label="秘密鍵" accept=".pem" error="ファイルを選んでください" />
      <FileField label="秘密鍵" accept=".pem" disabled />
    </div>
  ),
};
