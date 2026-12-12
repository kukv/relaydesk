import { useState } from "react";
import { AttachmentButton } from "../../ui/Attachment";
import { useOpenAttachment } from "./attachments";
import type { AttachmentLinkProps } from "./markdown";

// 本文・コメントの [name](attachment:<ID>)。クリックしてから download-url を取って開く
// (URL は 5 分で切れるので、描くときには取らない)
export function AttachmentLink({ workspaceId, attachmentId, children }: AttachmentLinkProps) {
  const open = useOpenAttachment(workspaceId);
  const [opening, setOpening] = useState(false);
  return (
    <AttachmentButton
      loading={opening}
      onClick={() => {
        if (opening) return;
        setOpening(true);
        void open(attachmentId).finally(() => setOpening(false));
      }}
    >
      {children}
    </AttachmentButton>
  );
}
