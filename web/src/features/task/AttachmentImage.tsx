import { AttachmentName, AttachmentPicture } from "../../ui/Attachment";
import { Spinner } from "../../ui/Spinner";
import { useDownloadUrl } from "./attachments";
import type { AttachmentImageProps } from "./markdown";

// 本文・コメントの ![name](attachment:<ID>)。download-url を取ってから <img> で描く。
// 取れない(消された添付など)ときは名前だけを出す
export function AttachmentImage({ workspaceId, attachmentId, alt }: AttachmentImageProps) {
  const url = useDownloadUrl(workspaceId, attachmentId);
  if (url.data !== undefined) return <AttachmentPicture src={url.data} alt={alt} />;
  if (url.isError) return <AttachmentName image>{alt}</AttachmentName>;
  return <Spinner label={`${alt} を読み込み中`} />;
}
