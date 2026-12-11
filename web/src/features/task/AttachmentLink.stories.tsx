import type { Meta, StoryObj } from "@storybook/react-vite";
import { sampleAttachments, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { taskRoutes } from "../../testing/taskRoutes";
import { AttachmentLink } from "./AttachmentLink";

const [, pdf] = sampleAttachments;

const meta: Meta<typeof AttachmentLink> = {
  title: "features/AttachmentLink",
  component: AttachmentLink,
  args: { workspaceId: sampleWorkspace.id, attachmentId: pdf.id, children: pdf.fileName },
  decorators: [withApi(taskRoutes().routes), (Story) => <div className="max-w-2xl bg-surface p-6 text-sm">{Story()}</div>],
};
export default meta;

// クリックしてから URL を取って開く
export const 通常: StoryObj<typeof AttachmentLink> = {};
