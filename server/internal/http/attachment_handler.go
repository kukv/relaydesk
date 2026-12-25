package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"

	"github.com/google/uuid"

	appattachment "github.com/kukv/relaydesk/server/internal/app/attachment"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/attachment"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
	"github.com/kukv/relaydesk/server/internal/http/api"
)

// attachmentField はアップロードの multipart でファイルを載せるフィールド名。
const attachmentField = "file"

// AttachmentManager は添付のユースケース。メンバーでない人の操作と、見られないプロジェクトのタスクの添付の操作は
// 実装側が ErrNotFound にする。
type AttachmentManager interface {
	// Upload は、添付してよいと確かめてから read を呼ぶ。
	Upload(ctx context.Context, actor user.ID, ws workspace.ID, t task.ID, read func() (appattachment.File, error)) (attachment.Attachment, error)
	List(ctx context.Context, actor user.ID, ws workspace.ID, t task.ID) ([]attachment.Attachment, error)
	DownloadURL(ctx context.Context, actor user.ID, ws workspace.ID, id attachment.ID) (appattachment.DownloadURL, error)
	Delete(ctx context.Context, actor user.ID, ws workspace.ID, id attachment.ID) error
}

func (h *Handler) ListTaskAttachments(ctx context.Context, req api.ListTaskAttachmentsRequestObject) (api.ListTaskAttachmentsResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	list, err := h.attachments.List(ctx, actor.ID, workspace.ID(req.WorkspaceId), task.ID(req.TaskId))
	if err != nil {
		return nil, err
	}
	out := make(api.ListTaskAttachments200JSONResponse, 0, len(list))
	for _, a := range list {
		out = append(out, toAPIAttachment(a))
	}
	return out, nil
}

func (h *Handler) UploadTaskAttachment(ctx context.Context, req api.UploadTaskAttachmentRequestObject) (api.UploadTaskAttachmentResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	a, err := h.attachments.Upload(ctx, actor.ID, workspace.ID(req.WorkspaceId), task.ID(req.TaskId), func() (appattachment.File, error) {
		return readUploadedFile(ctx, req.Body)
	})
	if err != nil {
		return nil, err
	}
	return api.UploadTaskAttachment201JSONResponse(toAPIAttachment(a)), nil
}

func (h *Handler) GetAttachmentDownloadURL(ctx context.Context, req api.GetAttachmentDownloadURLRequestObject) (api.GetAttachmentDownloadURLResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	u, err := h.attachments.DownloadURL(ctx, actor.ID, workspace.ID(req.WorkspaceId), attachment.ID(req.AttachmentId))
	if err != nil {
		return nil, err
	}
	return api.GetAttachmentDownloadURL200JSONResponse{Url: u.URL, ExpiresAt: u.ExpiresAt}, nil
}

func (h *Handler) DeleteAttachment(ctx context.Context, req api.DeleteAttachmentRequestObject) (api.DeleteAttachmentResponseObject, error) {
	actor, err := RequireRegistered(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.attachments.Delete(ctx, actor.ID, workspace.ID(req.WorkspaceId), attachment.ID(req.AttachmentId)); err != nil {
		return nil, err
	}
	return api.DeleteAttachment204Response{}, nil
}

// contentChunk は、アップロードの中身を持つかけら 1 つの大きさ。
const contentChunk = 256 << 10

// chunkedContent はアップロードの中身。届いた分だけ contentChunk ずつ確保して持つ(最後だけ短い)。io.ReadAll のように
// 伸ばすたびに写しを作ると、1 件でファイルの何倍ものメモリを使う。
type chunkedContent [][]byte

// readContent は r を終わりまで読み、中身と大きさを返す。
func readContent(r io.Reader) (chunkedContent, int64, error) {
	var c chunkedContent
	var size int64
	for {
		chunk := make([]byte, contentChunk)
		n, err := io.ReadFull(r, chunk)
		c, size = append(c, chunk[:n]), size+int64(n)
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return c, size, nil
		}
		if err != nil {
			return nil, 0, err
		}
	}
}

// ReadAt は io.ReaderAt の実装。io.SectionReader で包んで、ストレージの SDK が要る io.ReadSeeker にする。
func (c chunkedContent) ReadAt(p []byte, off int64) (int, error) {
	n := 0
	for i := int(off / contentChunk); n < len(p); i++ {
		at := int((off + int64(n)) % contentChunk)
		if i >= len(c) || at >= len(c[i]) {
			return n, io.EOF
		}
		n += copy(p[n:], c[i][at:])
	}
	return n, nil
}

// readUploadedFile は multipart の本文から file のパートを探し、中身を attachment.MaxBytes + 1 バイトまで読む。
// 上限を超えたら file too large(ErrValidation)。種類はクライアントの申告を信じず、中身の先頭 512 バイトから判定する。
// 名前はパートのファイル名。
func readUploadedFile(ctx context.Context, r *multipart.Reader) (appattachment.File, error) {
	if r == nil {
		return appattachment.File{}, fmt.Errorf("%w: multipart body is required", domain.ErrValidation)
	}
	for {
		part, err := r.NextPart()
		if errors.Is(err, io.EOF) {
			return appattachment.File{}, fmt.Errorf("%w: %q part is required", domain.ErrValidation, attachmentField)
		}
		if err != nil {
			return appattachment.File{}, multipartError(err)
		}
		if part.FormName() != attachmentField {
			continue
		}
		fileStarted(ctx)
		content, n, err := readContent(io.LimitReader(part, attachment.MaxBytes+1))
		if err != nil {
			return appattachment.File{}, multipartError(err)
		}
		size, err := attachment.NewSize(n)
		if err != nil {
			return appattachment.File{}, err
		}
		name, err := attachment.NewFileName(part.FileName())
		if err != nil {
			return appattachment.File{}, err
		}
		ct, err := attachment.NewContentType(http.DetectContentType(content[0]))
		if err != nil {
			return appattachment.File{}, err
		}
		return appattachment.File{Name: name, ContentType: ct, Size: size, Content: io.NewSectionReader(content, 0, n)}, nil
	}
}

// multipartError は multipart の読み取りの失敗を ErrValidation にする。本文の上限(http.MaxBytesReader)を超えたときは
// ファイルの上限超えと同じ file too large にする。
func multipartError(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return fmt.Errorf("%w: file too large", domain.ErrValidation)
	}
	return fmt.Errorf("%w: invalid multipart body: %v", domain.ErrValidation, err)
}

// toAPIAttachment は添付を表す。アップロードした人は ID だけを返し、表示名は画面がメンバーの一覧から引く。
func toAPIAttachment(a attachment.Attachment) api.Attachment {
	return api.Attachment{
		Id:          uuid.UUID(a.ID),
		TaskId:      uuid.UUID(a.TaskID),
		FileName:    a.FileName.String(),
		ContentType: a.ContentType.String(),
		Size:        a.Size.Int64(),
		Uploader:    toAPIPrincipal(a.Uploader),
		CreatedAt:   a.At,
	}
}
