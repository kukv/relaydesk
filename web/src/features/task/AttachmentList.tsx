import { Paperclip, Trash2 } from "lucide-react";
import { useId, useRef, useState } from "react";
import { AttachmentButton } from "../../ui/Attachment";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { ErrorState } from "../../ui/ErrorState";
import { IconButton } from "../../ui/IconButton";
import { isInlineImage, sizeText, useAttachments, useDeleteAttachment, useOpenAttachment, type Attachment } from "./attachments";

// タスクの添付の一覧(本文の下・子タスクの前)。名前で開き、owner・participant は確認してから消せる。
// 添付は本文・コメントの入力欄から足すので、ここに足す操作は置かない。添付が無ければ欄ごと出さない。
// 取れなければ欄に再試行を出す(「添付なし」と見分けられるように)

type Props = { workspaceId: string; taskId: string; canEdit: boolean };

export function AttachmentList({ workspaceId, taskId, canEdit }: Props) {
  const headingId = useId();
  const query = useAttachments(workspaceId, taskId);
  const attachments = query.data ?? [];
  const failed = query.data === undefined && query.isError;
  const remove = useDeleteAttachment(workspaceId, taskId);
  const [deleting, setDeleting] = useState<Attachment | null>(null);

  if (attachments.length === 0 && !failed) return null;
  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-2">
      <h2 id={headingId} className="m-0 text-ui font-semibold">
        添付
      </h2>
      {failed ? (
        <ErrorState
          message="添付を読み込めませんでした。再試行してください"
          onRetry={() => void query.refetch()}
          retrying={query.isFetching}
        />
      ) : (
        <ul aria-labelledby={headingId} className="m-0 list-none overflow-hidden rounded-card border border-line p-0">
          {attachments.map((a) => (
            <AttachmentRow
              key={a.id}
              workspaceId={workspaceId}
              attachment={a}
              onDelete={canEdit ? () => setDeleting(a) : undefined}
            />
          ))}
        </ul>
      )}
      <Dialog
        open={deleting !== null}
        onOpenChange={(open) => !open && setDeleting(null)}
        title="添付を削除しますか"
        footer={
          <>
            <Button variant="secondary" onClick={() => setDeleting(null)}>
              キャンセル
            </Button>
            <Button
              variant="danger"
              loading={remove.isPending}
              onClick={() => deleting && remove.mutate(deleting.id, { onSuccess: () => setDeleting(null) })}
            >
              削除する
            </Button>
          </>
        }
      >
        <p className="m-0">
          「{deleting?.fileName}」を削除します。本文やコメントのリンクからも開けなくなり、元に戻せません。
        </p>
      </Dialog>
    </section>
  );
}

function AttachmentRow({
  workspaceId,
  attachment,
  onDelete,
}: {
  workspaceId: string;
  attachment: Attachment;
  onDelete?: () => void;
}) {
  const open = useOpenAttachment(workspaceId);
  const [opening, setOpening] = useState(false);
  return (
    <li className="flex h-9 items-center gap-2.5 border-b border-line-soft px-3 text-ui last:border-b-0">
      <span className="flex min-w-0 flex-1">
        <AttachmentButton
          image={isInlineImage(attachment.contentType)}
          loading={opening}
          onClick={() => {
            if (opening) return;
            setOpening(true);
            void open(attachment.id).finally(() => setOpening(false));
          }}
        >
          {attachment.fileName}
        </AttachmentButton>
      </span>
      <span className="shrink-0 text-xs text-ink-sub tabular-nums">{sizeText(attachment.size)}</span>
      {onDelete && (
        <IconButton
          size="sm"
          label={`${attachment.fileName} を削除`}
          onClick={onDelete}
          icon={<Trash2 aria-hidden="true" className="size-3.5" strokeWidth={1.8} />}
        />
      )}
    </li>
  );
}

/** 入力欄の「ファイルを添付」。選んだファイルを onFiles に渡す(同じファイルを続けて選べるよう値を空に戻す)。 */
export function AttachFileButton({
  onFiles,
  uploading,
  disabled,
}: {
  onFiles: (files: File[]) => void;
  uploading: boolean;
  disabled?: boolean;
}) {
  const inputRef = useRef<HTMLInputElement>(null);
  return (
    <>
      <IconButton
        size="sm"
        label="ファイルを添付"
        aria-busy={uploading ? "true" : undefined}
        disabled={disabled}
        onClick={() => inputRef.current?.click()}
        icon={<Paperclip aria-hidden="true" className="size-4" strokeWidth={1.8} />}
      />
      <input
        ref={inputRef}
        type="file"
        multiple
        hidden
        tabIndex={-1}
        onChange={(e) => {
          const files = [...(e.target.files ?? [])];
          e.target.value = "";
          if (files.length > 0) onFiles(files);
        }}
      />
    </>
  );
}
