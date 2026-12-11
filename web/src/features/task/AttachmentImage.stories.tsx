import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute, pendingRoute } from "../../testing/fakeApi";
import { sampleAttachments, samplePictureUrl, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { taskRoutes } from "../../testing/taskRoutes";
import { AttachmentImage } from "./AttachmentImage";

const [image] = sampleAttachments;
const routes = taskRoutes().routes;
const urlPath = "/api/workspaces/{workspaceId}/attachments/{attachmentId}/download-url";
const withUrl = (route: (init: unknown) => unknown) => withApi({ ...routes, GET: { ...routes.GET, [urlPath]: route } });

const meta: Meta<typeof AttachmentImage> = {
  title: "features/AttachmentImage",
  component: AttachmentImage,
  args: { workspaceId: sampleWorkspace.id, attachmentId: image.id, alt: image.fileName },
  decorators: [(Story) => <div className="max-w-2xl bg-surface p-6 text-sm">{Story()}</div>],
};
export default meta;

type Story = StoryObj<typeof AttachmentImage>;

export const 通常: Story = {
  decorators: [withUrl(() => ({ data: { url: samplePictureUrl, expiresAt: "2026-12-12T00:05:00Z" } }))],
};

export const 読み込み中: Story = { decorators: [withUrl(pendingRoute)] };

// 消された添付などで URL を取れないときは名前だけ
export const 取れない: Story = { decorators: [withUrl(failingRoute)] };
