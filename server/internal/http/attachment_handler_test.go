package httpapi

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain/attachment"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

type apiAttachment struct {
	ID          string `json:"id"`
	TaskID      string `json:"taskId"`
	FileName    string `json:"fileName"`
	ContentType string `json:"contentType"`
	Size        int64  `json:"size"`
	Uploader    struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	} `json:"uploader"`
	CreatedAt string `json:"createdAt"`
}

func attachmentsPath(ws workspace.ID, id task.ID) string {
	return taskPath(ws, id) + "/attachments"
}

func attachmentPath(ws workspace.ID, id string) string {
	return "/api/workspaces/" + uuid.UUID(ws).String() + "/attachments/" + id
}

func downloadURLPath(ws workspace.ID, id string) string {
	return attachmentPath(ws, id) + "/download-url"
}

// keyOf は API が返した添付の ID から、オブジェクトのキーを作る。
func keyOf(t *testing.T, ws workspace.ID, id string) attachment.ObjectKey {
	t.Helper()
	aid, err := attachment.ParseID(id)
	if err != nil {
		t.Fatal(err)
	}
	return attachment.KeyOf(ws, aid)
}

// multipartBody は field に name というファイル名で content を載せた multipart の本文と Content-Type を返す。
func multipartBody(t *testing.T, field, name string, content []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile(field, name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf, mw.FormDataContentType()
}

// upload は token の利用者として id のタスクに、フィールド file で name・content のファイルを送る。
func upload(t *testing.T, router http.Handler, ws workspace.ID, id task.ID, token, name string, content []byte) *httptest.ResponseRecorder {
	t.Helper()
	body, ct := multipartBody(t, "file", name, content)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, attachmentsPath(ws, id), body)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", ct)
	router.ServeHTTP(w, req)
	return w
}

// mustUpload は upload して 201 を確かめ、添付を返す。
func mustUpload(t *testing.T, router http.Handler, ws workspace.ID, id task.ID, token, name string, content []byte) apiAttachment {
	t.Helper()
	w := upload(t, router, ws, id, token, name, content)
	if w.Code != http.StatusCreated {
		t.Fatalf("upload as %s: %d %s", token, w.Code, w.Body.String())
	}
	var a apiAttachment
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return a
}

func decodeAttachments(t *testing.T, w *httptest.ResponseRecorder) []apiAttachment {
	t.Helper()
	var v []apiAttachment
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return v
}

// attachmentRequests はタスク id とその添付 aid に対する、アップロード以外の 3 経路を並べる。
func attachmentRequests(ws workspace.ID, id task.ID, aid string) []projectReq {
	return []projectReq{
		{http.MethodGet, attachmentsPath(ws, id), ""},
		{http.MethodGet, downloadURLPath(ws, aid), ""},
		{http.MethodDelete, attachmentPath(ws, aid), ""},
	}
}

// 非公開プロジェクトのタスクの添付は、参加者でないメンバーにもワークスペース管理者にも、一覧・アップロード・
// download-url・削除のどれも 404。何も置かれない。
func TestAttachmentAPI_PrivateProjectHidden(t *testing.T) {
	e := newTaskEnv(t)
	a := mustUpload(t, e.router, e.wsA, e.privTask.ID, "owner", "secret.txt", []byte("非公開"))

	for _, token := range []string{"memberNP", "adminNP"} {
		if w := upload(t, e.router, e.wsA, e.privTask.ID, token, "x.txt", []byte("x")); w.Code != http.StatusNotFound {
			t.Errorf("upload as %s: %d %s, want 404", token, w.Code, w.Body.String())
		}
		for _, r := range attachmentRequests(e.wsA, e.privTask.ID, a.ID) {
			if w := request(e.router, r.method, r.path, token, r.body); w.Code != http.StatusNotFound {
				t.Errorf("%s %s as %s: %d %s, want 404", r.method, r.path, token, w.Code, w.Body.String())
			}
		}
	}
	if got := e.storage.Written(); len(got) != 1 {
		t.Errorf("written = %v, want only the owner's upload", got)
	}
	if w := request(e.router, http.MethodGet, attachmentsPath(e.wsA, e.privTask.ID), "owner", ""); w.Code != http.StatusOK || len(decodeAttachments(t, w)) != 1 {
		t.Errorf("owner's list: %d %s", w.Code, w.Body.String())
	}
}

// 公開プロジェクトのタスクを非公開プロジェクトへ移すと、参加者でない人には、自分が上げた添付も download-url が 404 になる。
func TestAttachmentAPI_HiddenAfterMoveToPrivate(t *testing.T) {
	e := newTaskEnv(t)
	mine := mustUpload(t, e.router, e.wsA, e.pubTask.ID, "memberNP", "mine.txt", []byte("上げた"))
	if w := request(e.router, http.MethodGet, downloadURLPath(e.wsA, mine.ID), "memberNP", ""); w.Code != http.StatusOK {
		t.Fatalf("download-url before move: %d %s", w.Code, w.Body.String())
	}
	w := request(e.router, http.MethodPost, movePath(e.wsA, e.pubTask.ID), "owner", moveBody(e.priv.ID))
	if w.Code != http.StatusOK {
		t.Fatalf("move: %d %s", w.Code, w.Body.String())
	}
	for _, r := range attachmentRequests(e.wsA, e.pubTask.ID, mine.ID) {
		if w := request(e.router, r.method, r.path, "memberNP", r.body); w.Code != http.StatusNotFound {
			t.Errorf("%s %s: %d %s, want 404", r.method, r.path, w.Code, w.Body.String())
		}
	}
	if w := request(e.router, http.MethodGet, downloadURLPath(e.wsA, mine.ID), "owner", ""); w.Code != http.StatusOK {
		t.Errorf("owner's download-url after move: %d %s", w.Code, w.Body.String())
	}
}

// 10 MiB を 1 バイトでも超えるファイルは 400 の file too large で、ストレージにも DB にも残らない。file の前の
// パートで本文の上限(10 MiB + 64 KiB)を超えたときも同じ。ちょうど 10 MiB は通る。
func TestAttachmentAPI_TooLargeIs400(t *testing.T) {
	e := newTaskEnv(t)
	w := upload(t, e.router, e.wsA, e.pubTask.ID, "owner", "big.bin", bytes.Repeat([]byte{'a'}, int(attachment.MaxBytes+1)))
	if w.Code != http.StatusBadRequest || !strings.Contains(errorMessage(t, w), "file too large") {
		t.Errorf("file over the limit: %d %s, want 400 file too large", w.Code, w.Body.String())
	}

	// file のパートは小さくても、先に読み飛ばすパートで本文の上限を超える。
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("padding", strings.Repeat("a", int(attachment.MaxBytes+64<<10))); err != nil {
		t.Fatal(err)
	}
	fw, err := mw.CreateFormFile("file", "small.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, attachmentsPath(e.wsA, e.pubTask.ID), &buf)
	req.Header.Set("Authorization", "Bearer owner")
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w = httptest.NewRecorder()
	e.router.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest || !strings.Contains(errorMessage(t, w), "file too large") {
		t.Errorf("body over the limit: %d %s, want 400 file too large", w.Code, w.Body.String())
	}
	if got := e.storage.Written(); len(got) != 0 {
		t.Errorf("written = %v, want nothing", got)
	}
	if w := request(e.router, http.MethodGet, attachmentsPath(e.wsA, e.pubTask.ID), "owner", ""); w.Code != http.StatusOK || len(decodeAttachments(t, w)) != 0 {
		t.Errorf("list after too large: %d %s", w.Code, w.Body.String())
	}

	a := mustUpload(t, e.router, e.wsA, e.pubTask.ID, "owner", "max.bin", bytes.Repeat([]byte{'a'}, int(attachment.MaxBytes)))
	if a.Size != attachment.MaxBytes || !e.storage.Has(keyOf(t, e.wsA, a.ID)) {
		t.Errorf("max size: %+v", a)
	}
}

// <html> で始まる中身は、名前が a.png でも種類は text/html で、ブラウザで開かせない(inline でない)。
func TestAttachmentAPI_HTMLIsNotInline(t *testing.T) {
	e := newTaskEnv(t)
	a := mustUpload(t, e.router, e.wsA, e.pubTask.ID, "owner", "a.png", []byte("<html><script>alert(1)</script></html>"))
	if a.ContentType != "text/html; charset=utf-8" || a.FileName != "a.png" {
		t.Errorf("uploaded = %+v", a)
	}
	if w := request(e.router, http.MethodGet, downloadURLPath(e.wsA, a.ID), "owner", ""); w.Code != http.StatusOK {
		t.Fatalf("download-url: %d %s", w.Code, w.Body.String())
	}
	if inline, ok := e.storage.Inline(keyOf(t, e.wsA, a.ID)); !ok || inline {
		t.Errorf("inline = %v (presigned %v), want false", inline, ok)
	}
}

// PNG の中身は image/png で、ブラウザで開かせる(inline)。応答は添付の形で、download-url は URL と期限を返す。
func TestAttachmentAPI_PNGIsInline(t *testing.T) {
	e := newTaskEnv(t)
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...)
	a := mustUpload(t, e.router, e.wsA, e.pubTask.ID, "owner", "画面.png", png)
	if a.ContentType != "image/png" || a.FileName != "画面.png" || a.Size != int64(len(png)) || a.TaskID != e.pubTask.ID.String() ||
		a.Uploader.Kind != "user" || a.CreatedAt == "" {
		t.Errorf("uploaded = %+v", a)
	}
	w := request(e.router, http.MethodGet, downloadURLPath(e.wsA, a.ID), "viewer", "")
	if w.Code != http.StatusOK {
		t.Fatalf("download-url as viewer: %d %s", w.Code, w.Body.String())
	}
	var u struct {
		URL       string `json:"url"`
		ExpiresAt string `json:"expiresAt"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &u); err != nil || u.URL == "" || u.ExpiresAt == "" {
		t.Errorf("download-url = %s, %v", w.Body.String(), err)
	}
	if inline, ok := e.storage.Inline(keyOf(t, e.wsA, a.ID)); !ok || !inline {
		t.Errorf("inline = %v (presigned %v), want true", inline, ok)
	}
}

// Viewer は添付をアップロードできず消せない(403)。アップロードは何も置かない。
func TestAttachmentAPI_ViewerCannotUpload(t *testing.T) {
	e := newTaskEnv(t)
	a := mustUpload(t, e.router, e.wsA, e.pubTask.ID, "owner", "a.txt", []byte("x"))
	if w := upload(t, e.router, e.wsA, e.pubTask.ID, "viewer", "b.txt", []byte("y")); w.Code != http.StatusForbidden {
		t.Errorf("upload as viewer: %d %s, want 403", w.Code, w.Body.String())
	}
	if w := request(e.router, http.MethodDelete, attachmentPath(e.wsA, a.ID), "viewer", ""); w.Code != http.StatusForbidden {
		t.Errorf("delete as viewer: %d %s, want 403", w.Code, w.Body.String())
	}
	if got := e.storage.Written(); len(got) != 1 {
		t.Errorf("written = %v, want only the owner's upload", got)
	}
	if !e.storage.Has(keyOf(t, e.wsA, a.ID)) {
		t.Error("object was deleted by a viewer")
	}
}

// タスクを消すと、その添付の行とオブジェクトが消える。ほかのタスクの添付は残る。
func TestDeleteTask_DeletesAttachmentObjects(t *testing.T) {
	e := newTaskEnv(t)
	first := mustUpload(t, e.router, e.wsA, e.pubTask.ID, "owner", "1.txt", []byte("1"))
	second := mustUpload(t, e.router, e.wsA, e.pubTask.ID, "owner", "2.txt", []byte("2"))
	other := mustUpload(t, e.router, e.wsA, e.privTask.ID, "owner", "3.txt", []byte("3"))

	if w := request(e.router, http.MethodDelete, taskPath(e.wsA, e.pubTask.ID), "owner", ""); w.Code != http.StatusNoContent {
		t.Fatalf("delete task: %d %s", w.Code, w.Body.String())
	}
	if e.storage.Has(keyOf(t, e.wsA, first.ID)) || e.storage.Has(keyOf(t, e.wsA, second.ID)) {
		t.Error("objects of the deleted task are left")
	}
	if !e.storage.Has(keyOf(t, e.wsA, other.ID)) {
		t.Error("object of another task was deleted")
	}
	if w := request(e.router, http.MethodGet, downloadURLPath(e.wsA, first.ID), "owner", ""); w.Code != http.StatusNotFound {
		t.Errorf("download-url of a deleted task's attachment: %d %s, want 404", w.Code, w.Body.String())
	}
}
