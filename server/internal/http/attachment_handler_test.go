package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	appattachment "github.com/kukv/relaydesk/server/internal/app/attachment"
	"github.com/kukv/relaydesk/server/internal/domain/access"
	"github.com/kukv/relaydesk/server/internal/domain/attachment"
	"github.com/kukv/relaydesk/server/internal/domain/project"
	"github.com/kukv/relaydesk/server/internal/domain/task"
	"github.com/kukv/relaydesk/server/internal/domain/user"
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
// パートが大きすぎるときも 400 で、ファイルの大きさのせいにはしない。ちょうど 10 MiB は通る。
func TestAttachmentAPI_TooLargeIs400(t *testing.T) {
	e := newTaskEnv(t)
	w := upload(t, e.router, e.wsA, e.pubTask.ID, "owner", "big.bin", bytes.Repeat([]byte{'a'}, int(attachment.MaxBytes+1)))
	if w.Code != http.StatusBadRequest || !strings.Contains(errorMessage(t, w), "file too large") {
		t.Errorf("file over the limit: %d %s, want 400 file too large", w.Code, w.Body.String())
	}

	// file のパートは小さくても、先に読み飛ばすパートが大きすぎる。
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
	if w.Code != http.StatusBadRequest || !strings.Contains(errorMessage(t, w), "too much data before the file part") {
		t.Errorf("large part before the file: %d %s, want 400 too much data before the file part", w.Code, w.Body.String())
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

// 見られない・書けない人のアップロードは、本文を待たずに断る(実際の接続で確かめる)。
func TestAttachmentAPI_UnauthorizedRejectedBeforeBody(t *testing.T) {
	e := newTaskEnv(t)
	srv := httptest.NewServer(e.router)
	defer srv.Close()
	defer srv.CloseClientConnections() // 応答が無いまま失敗したときも、本文の期限まで待たずに終える
	for _, tc := range []struct {
		name, token string
		task        task.ID
		status      int
	}{
		{"参加者でないメンバー", "memberNP", e.privTask.ID, http.StatusNotFound},
		{"ワークスペースのメンバーでない人", "adminB", e.pubTask.ID, http.StatusNotFound},
		{"Viewer", "viewer", e.pubTask.ID, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 本文は 10 MiB と名乗って何も送らない。サーバが本文を待つと、応答が無いまま 5 秒で本文が切れて失敗する。
			body, w := io.Pipe()
			defer time.AfterFunc(5*time.Second, func() { _ = w.Close() }).Stop()
			req, err := http.NewRequest(http.MethodPost, srv.URL+attachmentsPath(e.wsA, tc.task), body)
			if err != nil {
				t.Fatal(err)
			}
			req.ContentLength = attachment.MaxBytes
			req.Header.Set("Authorization", "Bearer "+tc.token)
			req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("no response before the body: %v", err)
			}
			defer func() { _ = res.Body.Close() }()
			if res.StatusCode != tc.status {
				t.Errorf("got %d, want %d", res.StatusCode, tc.status)
			}
		})
	}
}

// file のパートの見出しが終わるまでに読むのは multipartOverhead まで。巨大な見出しは、1 本の文字列として読む前に断る。
func TestAttachmentAPI_HugePartHeaderRejected(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := writableTask{}
	svc := appattachment.NewService(appattachment.Deps{Scopes: w, Projects: w, Tasks: w, Now: time.Now})
	r := NewRouter(RouterDeps{API: NewHandler(HandlerDeps{Attachments: svc}), Auth: Authenticate(fakeVerifier{}, fakeResolver{}), SPA: testSPA})
	small := "--x\r\nContent-Disposition: form-data; name=\"other\"\r\n\r\nx\r\n"
	for name, before := range map[string]string{"最初のパート": "", "2 つ目のパート": small} {
		sent := before + "--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.txt\"\r\nX: " +
			strings.Repeat("a", 1<<20) + "\r\n\r\nx\r\n--x--\r\n"
		body := &watchedBody{ReadCloser: io.NopCloser(strings.NewReader(sent))}
		req := httptest.NewRequest(http.MethodPost, testTaskPath+"/attachments", body)
		req.Header.Set("Authorization", "Bearer good")
		req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		if res.Code != http.StatusBadRequest || !strings.Contains(errorMessage(t, res), "too much data before the file part") {
			t.Errorf("%s: got %d %s, want 400 too much data before the file part", name, res.Code, res.Body.String())
		}
		if body.got.n > multipartOverhead {
			t.Errorf("%s: read %d bytes, want at most %d", name, body.got.n, multipartOverhead)
		}
	}
}

// stuckStorage は応答しないストレージ。ctx が終わるまで戻らない。
type stuckStorage struct{ appattachment.Storage }

func (stuckStorage) Put(ctx context.Context, _ attachment.ObjectKey, _ io.ReadSeeker, _ attachment.Size, _ attachment.ContentType) error {
	<-ctx.Done()
	return ctx.Err()
}

func (stuckStorage) Delete(ctx context.Context, _ attachment.ObjectKey) error {
	<-ctx.Done()
	return ctx.Err()
}

// writableTask は、誰でも書けるプロジェクトのタスクとして答える。
type writableTask struct {
	appattachment.TaskLocator
	appattachment.ProjectScoper
}

func (writableTask) Scope(_ context.Context, actor user.ID, ws workspace.ID) (access.WorkspaceScope, error) {
	return access.GrantWorkspace(uuid.UUID(ws), actor.Principal(), access.RoleMember), nil
}

func (writableTask) Locate(context.Context, access.WorkspaceScope, task.ID) (project.ID, error) {
	return project.NewID(), nil
}

func (w writableTask) ProjectScope(ctx context.Context, actor user.ID, ws workspace.ID, id project.ID) (access.ProjectScope, error) {
	scope, err := w.Scope(ctx, actor, ws)
	return access.GrantProject(scope, uuid.UUID(id), access.ProjectRoleParticipant), err
}

// ストレージが応答しなければ、アップロードは期限で 500 になり、枠を返す(次のアップロードが 429 にならない)。置きかけの
// 中身を消すのを待ち続けることもない。時刻は synctest が進めるので、実際には待たない。
func TestAttachmentAPI_StuckStorageReleasesSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		w := writableTask{}
		svc := appattachment.NewService(appattachment.Deps{Storage: stuckStorage{}, Scopes: w, Projects: w, Tasks: w, Now: time.Now})
		r := NewRouter(RouterDeps{API: NewHandler(HandlerDeps{Attachments: svc}), Auth: Authenticate(fakeVerifier{}, fakeResolver{}), SPA: testSPA})
		for range maxUploadsPerUser + 1 {
			start := time.Now()
			res := upload(t, r, workspace.NewID(), task.NewID(), "good", "a.txt", []byte("x"))
			if res.Code != http.StatusInternalServerError {
				t.Errorf("got %d %s, want 500", res.Code, res.Body.String())
			}
			if d := time.Since(start); d > 2*time.Minute {
				t.Errorf("took %s, want a bounded wait", d)
			}
		}
	})
}

// 読んだ中身は seek して読み直せ、かけらの境をまたいでも変わらない。読む間に確保するのは、中身の大きさにかけら 1 つ分を
// 足したほどに収まる(伸ばすたびに写しを作らない)。
func TestReadUploadedFile_Chunks(t *testing.T) {
	for _, size := range []int{1, contentChunk - 1, contentChunk, contentChunk + 1, int(attachment.MaxBytes)} {
		want := make([]byte, size)
		for i := range want {
			want[i] = byte(i ^ i>>8 ^ i>>16)
		}
		body, ct := multipartBody(t, "file", "a.bin", want)
		_, params, err := mime.ParseMediaType(ct)
		if err != nil {
			t.Fatal(err)
		}
		r := multipart.NewReader(body, params["boundary"])
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		f, err := readUploadedFile(t.Context(), r)
		runtime.ReadMemStats(&after)
		if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		if got, limit := after.TotalAlloc-before.TotalAlloc, uint64(size+2*contentChunk); got > limit {
			t.Errorf("size %d: allocated %d bytes, want at most %d", size, got, limit)
		}
		if f.Size.Int64() != int64(size) {
			t.Errorf("size = %d, want %d", f.Size.Int64(), size)
		}
		for range 2 {
			if _, err := f.Content.Seek(0, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			if got, err := io.ReadAll(f.Content); err != nil || !bytes.Equal(got, want) {
				t.Errorf("size %d: read back %d bytes (%v), want the same content", size, len(got), err)
			}
		}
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
