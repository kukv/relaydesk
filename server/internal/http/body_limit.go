package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/http/inflight"
	"github.com/kukv/relaydesk/server/internal/http/jsonlimit"
)

// JSON の本文の上限。文字数の上限は domain にあり、JSON でいちばん長くエスケープすると(BMP の外の文字を
// サロゲートペアの \uXXXX\uXXXX にすると)1 文字 12 バイトになる。経路と上限の対応は TestJSONBodyLimits が確かめる。
const (
	// maxJSONBody は既定の上限。名前(100 字)と説明(2,000 字)を持つ本文で約 25KB。件数に上限の無いステータスの並べ替えも、
	// ID(1 件 39 バイト)を 1,600 件まで並べられる。
	maxJSONBody int64 = 64 << 10
	// maxMediumBody はコメントの本文・エージェントの指示文(20,000 字で 240KB)、プロパティの選択肢(100 件で約 140KB)、
	// GitHub App の秘密鍵(16,384 字の ASCII で最長 98KB)を持つ経路の上限。
	maxMediumBody int64 = 512 << 10
	// maxLargeBody はタスクとルールの上限。タスクの本文(10 万字)は、いちばん長くエスケープしても 1.2MB。text のプロパティ
	// (1 件 2,000 字、共通と専用で 200 件まで)やルールのコメント(20,000 字を 10 件まで)もすべて上限まで埋めた本文は、
	// エスケープしない UTF-8(1 文字 4 バイトまで)なら収まり、全部の文字をエスケープすると超える。
	maxLargeBody int64 = 2 << 20
)

// largerJSONBodies は、maxJSONBody より大きい本文を受ける経路(メソッドと gin のパターン)と、その上限。
var largerJSONBodies = map[string]int64{
	"POST /api/workspaces/:workspaceId/projects/:projectId/tasks": maxLargeBody,
	"PATCH /api/workspaces/:workspaceId/tasks/:taskId":            maxLargeBody,
	"POST /api/workspaces/:workspaceId/rules":                     maxLargeBody,
	"PATCH /api/workspaces/:workspaceId/rules/:ruleId":            maxLargeBody,
	"POST /api/workspaces/:workspaceId/projects/:projectId/rules": maxLargeBody,

	"POST /api/workspaces/:workspaceId/tasks/:taskId/comments":                      maxMediumBody,
	"PATCH /api/workspaces/:workspaceId/comments/:commentId":                        maxMediumBody,
	"POST /api/workspaces/:workspaceId/agents":                                      maxMediumBody,
	"PATCH /api/workspaces/:workspaceId/agents/:agentId":                            maxMediumBody,
	"POST /api/workspaces/:workspaceId/properties":                                  maxMediumBody,
	"PATCH /api/workspaces/:workspaceId/properties/:propertyId":                     maxMediumBody,
	"PATCH /api/workspaces/:workspaceId/projects/:projectId/properties/:propertyId": maxMediumBody,
	"POST /api/workspaces/:workspaceId/projects/:projectId/properties":              maxMediumBody,
	"POST /api/workspaces/:workspaceId/github/app":                                  maxMediumBody,
	"PUT /api/workspaces/:workspaceId/github/app/private-key":                       maxMediumBody,
	"POST /api/workspaces/:workspaceId/github/reviewer-app":                         maxMediumBody,
	"PUT /api/workspaces/:workspaceId/github/reviewer-app/private-key":              maxMediumBody,
}

func jsonBodyLimit(method, route string) int64 {
	if n, ok := largerJSONBodies[method+" "+route]; ok {
		return n
	}
	return maxJSONBody
}

// 本文を持つ要求の同時処理数。どちらも 1 人で使い切れない数にし、遅い送信者が枠を握っても(最長で bodyReadTimeout)
// ほかの利用者を締め出さないようにする。
//
// 復号した値は、本文が maxJSONBody までなら最大 2.0MB、maxLargeBody までなら 4.6MB(どちらも値を map で持つプロパティを
// 並べた実測)で、復号中はその写しも要る。枠を埋め続ける負荷(4〜10 人、GOMAXPROCS=2)での最大 RSS は 189MB で、
// Pod の上限(256Mi)に収まる。
const (
	maxJSONRequests        = 32
	maxJSONRequestsPerUser = 10 // 画面の一括操作は 1 つのタブで 5 本まで同時に送る
	// maxJSONBody を超える本文は、上の枠に加えてこちらの枠も取る。
	maxLargeRequests        = 4
	maxLargeRequestsPerUser = 2
)

// 添付のアップロードの同時処理数。中身(1 件 attachment.MaxBytes まで)は、ストレージへ置き終えるまでメモリに持つ。
//
// JSON の本文の枠を埋め続ける負荷と同時でも、最大 RSS が Pod の上限(256Mi)に収まる数にする(GOMAXPROCS=2 の実測で
// 164〜258MB)。1 人 1 件にするのは、遅い送信者が 1 人で全体の枠を(最長で attachmentReadTimeout)占めないため。画面は
// 1 件ずつ送り、429 なら待って送り直す(web の useUploadAttachment)。
const (
	maxUploads        = 2
	maxUploadsPerUser = 1
)

// sessionRoute は未登録の利用者が自分を登録する経路。
const sessionRoute = "/api/session"

// requireRegistered は未登録の利用者を、本文を読む前に断る。登録そのもの(POST /api/session)だけは通す。
func requireRegistered() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodPost && c.FullPath() == sessionRoute {
			return
		}
		if _, err := RequireRegistered(c.Request.Context()); err != nil {
			WriteError(c, err)
		}
	}
}

// guardJSONBody は JSON の本文を、生成コードが構造体へ復号する前に読み切り、値の数が多すぎれば断る。同時に処理する数も
// 絞り、超えた要求は待たせず 429 と Retry-After で断る。大きさの上限と読み取りの期限は limitBody が先に掛けておく。
//
// 枠は本文を読む前に取る(読みかけの本文もメモリを持つため)。大きい本文の枠だけは、maxJSONBody を超えて届いてから取る。
// 要求が名乗った長さや経路で決めると、大きい本文を受ける経路の普段の小さな要求まで、少ない枠を取り合う。
func guardJSONBody() gin.HandlerFunc {
	requests := inflight.NewLimiter(maxJSONRequests, maxJSONRequestsPerUser)
	large := inflight.NewLimiter(maxLargeRequests, maxLargeRequestsPerUser)
	return func(c *gin.Context) {
		if !hasJSONBody(c) {
			return
		}
		id := SessionFrom(c.Request.Context()).User.ID
		if !requests.Acquire(id) {
			tooManyRequests(c)
			return
		}
		defer requests.Release(id)

		var body bytes.Buffer
		_, err := body.ReadFrom(io.LimitReader(c.Request.Body, maxJSONBody+1))
		if err == nil && int64(body.Len()) > maxJSONBody {
			if !large.Acquire(id) {
				tooManyRequests(c)
				return
			}
			defer large.Release(id)
			_, err = body.ReadFrom(c.Request.Body)
		}
		if err != nil {
			WriteError(c, fmt.Errorf("%w: invalid request: %v", domain.ErrValidation, err))
			return
		}
		if jsonlimit.TooManyValues(body.Bytes(), jsonlimit.MaxValues) {
			WriteError(c, fmt.Errorf("%w: request body has too many values", domain.ErrValidation))
			return
		}
		c.Request.Body = io.NopCloser(&body)
		c.Next()
	}
}

// uploadBody は添付のアップロードの本文。file のパートの見出しが終わるまで(fileStarted を呼ぶまで)は、multipartOverhead
// までしか読ませない。multipart.Reader は見出しの 1 行を 1 本の文字列として読み、伸ばすたびに写しを作るので、巨大な
// 見出しは同じ大きさのファイルの何倍ものメモリを使う。
type uploadBody struct {
	io.ReadCloser
	head int64 // 見出しとして、あと何バイト読ませるか
	file bool
}

func (b *uploadBody) Read(p []byte) (int, error) {
	if b.file {
		return b.ReadCloser.Read(p)
	}
	if b.head <= 0 {
		return 0, errBeforeFile
	}
	n, err := b.ReadCloser.Read(p[:min(int64(len(p)), b.head)])
	b.head -= int64(n)
	return n, err
}

// errBeforeFile は、file のパートの中身が始まる前に multipartOverhead を超えたことを表す。
var errBeforeFile = errors.New("too much data before the file part")

type uploadBodyKey struct{}

// fileStarted は、file のパートの見出しを読み終えたことを ctx の要求の uploadBody に伝える。
func fileStarted(ctx context.Context) {
	if b, ok := ctx.Value(uploadBodyKey{}).(*uploadBody); ok {
		b.file = true
	}
}

// limitUploads は添付のアップロードを同時に処理する数を絞り、超えた要求は本文を読まずに 429 と Retry-After で断る。
// 通した要求の本文は uploadBody で包む。
func limitUploads() gin.HandlerFunc {
	uploads := inflight.NewLimiter(maxUploads, maxUploadsPerUser)
	return func(c *gin.Context) {
		if !isAttachmentUpload(c) {
			return
		}
		id := SessionFrom(c.Request.Context()).User.ID
		if !uploads.Acquire(id) {
			tooManyRequests(c)
			return
		}
		defer uploads.Release(id)
		body := &uploadBody{ReadCloser: c.Request.Body, head: multipartOverhead}
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), uploadBodyKey{}, body))
		c.Request.Body = body
		c.Next()
	}
}

// hasJSONBody は生成コードが JSON として復号しうる本文を持つ要求かを返す。GET は本文を読まず、SSE のように長く続くので
// 枠を取らせない。添付のアップロード(multipart)と、本文を読まず未登録でも呼べる POST /api/session も対象にしない。
func hasJSONBody(c *gin.Context) bool {
	return c.Request.ContentLength != 0 && c.Request.Method != http.MethodGet &&
		!isAttachmentUpload(c) && c.FullPath() != sessionRoute
}

func isAttachmentUpload(c *gin.Context) bool {
	return c.Request.Method == http.MethodPost && c.FullPath() == attachmentUploadRoute
}

// tooManyRequests は同時処理数の上限を超えた要求を断る。openapi の ErrorCode に無い(足すと契約の破壊的変更になる)ので、
// SSE と MCP の 429 と同じく、本文はテキストにする。
func tooManyRequests(c *gin.Context) {
	c.Header("Retry-After", "1")
	c.String(http.StatusTooManyRequests, "too many concurrent requests")
	c.Abort()
}
