import type { Meta, StoryObj } from "@storybook/react-vite";
import { samplePictureUrl } from "../testing/samples";
import { AttachmentButton, AttachmentName, AttachmentPicture } from "./Attachment";

const meta: Meta<typeof AttachmentButton> = { title: "ui/Attachment", component: AttachmentButton };
export default meta;

export const 種類: StoryObj<typeof AttachmentButton> = {
  render: () => (
    <div className="flex max-w-lg flex-col items-start gap-3 bg-surface p-6 text-sm">
      <AttachmentButton>一覧の仕様.pdf</AttachmentButton>
      <AttachmentButton image>一覧の画面案.png</AttachmentButton>
      <AttachmentButton loading>開いているファイル.zip</AttachmentButton>
      <AttachmentName>消された添付.txt</AttachmentName>
      <AttachmentPicture src={samplePictureUrl} alt="一覧の画面案.png" />
    </div>
  ),
};
