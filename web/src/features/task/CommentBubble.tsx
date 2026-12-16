import { MoreHorizontal } from "lucide-react";
import { useState, type ReactNode } from "react";
import { Avatar } from "../../ui/Avatar";
import { Bubble } from "../../ui/Bubble";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { IconButton } from "../../ui/IconButton";
import { Menu } from "../../ui/Menu";
import type { RuleNames } from "../rules/useRules";
import { dateTimeText } from "../tasks/dates";
import type { Member } from "../workspace/useMembers";
import { AttachmentImage } from "./AttachmentImage";
import { AttachmentLink } from "./AttachmentLink";
import { CommentComposer } from "./CommentComposer";
import { Markdown } from "./markdown";
import { commentAuthorName, useDeleteComment, useUpdateComment, type Comment } from "./useTask";

// 1 つのコメント: アバターの横からしっぽ付きの吹き出し(見本 A-detail)。
// 自分のコメントだけ編集・削除のメニューを出す。編集中の文字は CommentComposer の中で持つ(取り直しで消えない)

type Props = {
  workspaceId: string;
  projectId: string;
  taskId: string;
  comment: Comment;
  members: Member[];
  // コメントを書いたルールの名前を引く(読み込み中は無い)
  ruleName: RuleNames | undefined;
  // 自分が書いたコメント(編集・削除のメニューを出す)
  mine: boolean;
  // コメントできる(owner・participant)。返信と、自分のコメントの編集・削除を出す
  canComment: boolean;
  onReply: () => void;
  // 本文と「返信」の間に置くもの(質問の選択肢・提案の承認)
  children?: ReactNode;
};

/** コメントの吹き出し(article)の id。質問を見るのスクロール先。 */
export const commentAnchorId = (commentId: string) => `comment-${commentId}`;

export function CommentBubble({
  workspaceId,
  projectId,
  taskId,
  comment,
  members,
  ruleName,
  mine,
  canComment,
  onReply,
  children,
}: Props) {
  const update = useUpdateComment(workspaceId, taskId);
  const remove = useDeleteComment(workspaceId, taskId);
  const [editing, setEditing] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const name = commentAuthorName(comment, members, ruleName);
  // ルールのコメントは author が無く mine にならないので、編集・削除のメニューは出ない
  const canChange = mine && canComment && !comment.deleted;

  return (
    <article id={commentAnchorId(comment.id)} aria-label={`${name} のコメント`} className="flex gap-2.5">
      <Avatar kind={comment.author?.kind ?? "rule"} name={name} size="lg" />
      <Bubble>
        <div className="flex flex-wrap items-baseline gap-2">
          <span className="text-ui font-semibold">{name}</span>
          <span className="text-xs text-ink-sub tabular-nums">{dateTimeText(comment.createdAt)}</span>
          {comment.editedAt !== undefined && !comment.deleted && (
            <span className="text-xs text-ink-sub">編集済み</span>
          )}
          <span className="flex-1" />
          {canChange && !editing && (
            <Menu
              trigger={
                <IconButton
                  size="sm"
                  label="コメントの操作"
                  icon={<MoreHorizontal aria-hidden="true" className="size-3.5" strokeWidth={2} />}
                />
              }
              items={[
                { label: "編集", onSelect: () => setEditing(true) },
                { label: "削除", danger: true, onSelect: () => setDeleting(true) },
              ]}
            />
          )}
        </div>
        {comment.deleted ? (
          <p className="m-0 text-sm text-ink-sub">このコメントは削除されました</p>
        ) : editing ? (
          <CommentComposer
            workspaceId={workspaceId}
            projectId={projectId}
            taskId={taskId}
            label="コメントを編集"
            submitLabel="保存"
            initialBody={comment.body}
            autoFocus
            onSubmit={(body) =>
              update.mutateAsync({ commentId: comment.id, body }).then(() => setEditing(false))
            }
            onCancel={() => setEditing(false)}
          />
        ) : (
          <Markdown
            source={comment.body}
            workspaceId={workspaceId}
            attachmentLink={AttachmentLink}
            attachmentImage={AttachmentImage}
          />
        )}
        {!comment.deleted && !editing && children}
        {canComment && !comment.deleted && !editing && (
          <div className="-ml-2.5 flex">
            <Button variant="ghost" size="sm" onClick={onReply}>
              返信
            </Button>
          </div>
        )}
      </Bubble>
      <Dialog
        open={deleting}
        onOpenChange={setDeleting}
        title="コメントを削除しますか"
        footer={
          <>
            <Button variant="secondary" onClick={() => setDeleting(false)}>
              キャンセル
            </Button>
            <Button
              variant="danger"
              loading={remove.isPending}
              onClick={() => remove.mutate(comment.id, { onSuccess: () => setDeleting(false) })}
            >
              削除する
            </Button>
          </>
        }
      >
        <p className="m-0 text-ui">本文は消え、「このコメントは削除されました」とだけ残ります。</p>
      </Dialog>
    </article>
  );
}
