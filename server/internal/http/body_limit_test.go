package httpapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/gin-gonic/gin"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/user"
	"github.com/kukv/relaydesk/server/internal/http/api"
	"github.com/kukv/relaydesk/server/internal/http/jsonlimit"
)

// reachedAPI は生成コードのハンドラ(本文を復号する)まで届いた要求の数を数える API。
type reachedAPI struct {
	api.ServerInterface
	reached *int
}

func (a reachedAPI) CreateWorkspaceRule(c *gin.Context, _ api.WorkspaceId) {
	*a.reached++
	c.Status(http.StatusOK)
}

func newReachedRouter(resolverErr error) (*gin.Engine, *int) {
	gin.SetMode(gin.TestMode)
	reached := new(int)
	return NewRouter(RouterDeps{
		API:  reachedAPI{reached: reached},
		Auth: Authenticate(fakeVerifier{}, fakeResolver{err: resolverErr}),
		SPA:  testSPA,
	}), reached
}

const testRulesPath = "/api/workspaces/" + testWorkspace + "/rules"

// 小さな要素を大量に並べた本文は、大きさの上限の中でも、構造体へ復号する前に拒む。
func TestRouter_ManyJSONValuesRejectedBeforeDecode(t *testing.T) {
	r, reached := newReachedRouter(nil)
	body := `{"name":"x","trigger":{"kind":"task_created"},"actions":[` + strings.Repeat("0,", 700_000) + `0]}`
	w := sendBody(r, http.MethodPost, testRulesPath, strings.NewReader(body))
	if w.Code != http.StatusBadRequest || errorCode(t, w) != "validation" {
		t.Errorf("got %d %s, want 400 validation", w.Code, w.Body.String())
	}
	if *reached != 0 {
		t.Error("the body reached the handler that decodes it")
	}
}

// 未登録の利用者の本文は、復号する前に 403 で拒む。
func TestRouter_UnregisteredRejectedBeforeDecode(t *testing.T) {
	r, reached := newReachedRouter(domain.ErrNotFound)
	w := sendBody(r, http.MethodPost, testRulesPath, strings.NewReader(`{}`))
	if w.Code != http.StatusForbidden || errorCode(t, w) != "not_registered" {
		t.Errorf("got %d %s, want 403 not_registered", w.Code, w.Body.String())
	}
	if *reached != 0 {
		t.Error("the body reached the handler that decodes it")
	}
}

// maxChars は本文の文字列の欄の、domain が許すいちばん長い文字数。スキーマごとに違う欄は「スキーマ名.欄」で引く。
var maxChars = map[string]int{
	"name": 100, "displayName": 100, "description": 2000, "email": 320, "color": 7, "key": 10, "title": 200,
	"TaskCreateInput.body": 100_000, "TaskUpdateInput.body": 100_000, "body": 20_000, "instructions": 20_000,
	"value":  2000, // プロパティの値でいちばん長いのは text と url
	"fields": 40, "fullName": 140, "sandboxImage": 255, "organization": 39, "slug": 100, "code": 200, "state": 200, "url": 2048,
}

// maxItems は本文の配列の欄の、いちばん多い件数。domain に上限の無いもの(ステータスの ids・assignees)は余裕を見た数。
var maxItems = map[string]int{
	"ids": 1000, "propertyIds": 1000, "labelIds": 500, "assignees": 100, "properties": 200, "options": 100, "fields": 20,
	"conditions": 10, "actions": 10, "agentOptions": 20,
}

// maxBodySize は、文字列の 1 文字を perChar バイトとしたときの、schema の本文のいちばん長い JSON のバイト数を返す。
func maxBodySize(t *testing.T, ref *openapi3.SchemaRef, owner, field string, perChar int) int {
	t.Helper()
	s := ref.Value
	if i := strings.LastIndex(ref.Ref, "/"); i >= 0 {
		owner = ref.Ref[i+1:]
	}
	chars := func() int {
		for _, k := range []string{owner + "." + field, field} {
			if n, ok := maxChars[k]; ok {
				return n*perChar + 2
			}
		}
		t.Fatalf("%s.%s: maxChars に文字数の上限を足し、経路の上限(largerJSONBodies)に収まるかを確かめる", owner, field)
		return 0
	}
	switch {
	case s.Extensions["x-go-type"] != nil:
		return chars()
	case len(s.Enum) > 0, s.Type.Is("boolean"), s.Type.Is("integer"), s.Format == "uuid", s.Format == "date", s.Format == "date-time":
		return 40
	case s.MaxLength != nil:
		return int(*s.MaxLength)*min(perChar, 6) + 2 // 秘密鍵。ASCII なので、エスケープしても 1 文字 6 バイト
	case s.Type.Is("string"):
		return chars()
	case s.Type.Is("array"):
		n, ok := maxItems[field]
		if !ok {
			t.Fatalf("%s.%s: maxItems に件数の上限を足し、経路の上限(largerJSONBodies)に収まるかを確かめる", owner, field)
		}
		return n*(maxBodySize(t, s.Items, owner, field, perChar)+1) + 2
	case s.Type.Is("object"):
		size := 2
		for name, p := range s.Properties {
			size += len(name) + 4 + maxBodySize(t, p, owner, name, perChar)
		}
		return size
	}
	t.Fatalf("%s.%s: 大きさを見積もれないスキーマ", owner, field)
	return 0
}

// maxBodyValues は、schema の本文の欄をすべて件数の上限まで埋めたときの、jsonlimit が数える値の数を返す。
func maxBodyValues(ref *openapi3.SchemaRef, field string) int {
	s := ref.Value
	switch {
	case s.Extensions["x-go-type"] != nil:
		return maxItems["options"] // 選択肢をすべて選んだ multi_select(人の値は上限が無いので、同じ 100 件までと見積もる)
	case s.Type.Is("array"):
		return maxItems[field] * (maxBodyValues(s.Items, field) + 1)
	case s.Type.Is("object"):
		n := len(s.Properties)
		for name, p := range s.Properties {
			n += maxBodyValues(p, name)
		}
		return n
	}
	return 0
}

// openapi のどの経路の上限も、その本文の欄をすべて上限まで埋めた要求を通す。大きい上限は、要る経路だけにある。
func TestJSONBodyLimits(t *testing.T) {
	spec, err := api.GetSpec()
	if err != nil {
		t.Fatal(err)
	}
	pathParam := regexp.MustCompile(`\{(\w+)\}`)
	seen := map[string]bool{}
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			if op.RequestBody == nil {
				continue
			}
			content := op.RequestBody.Value.Content["application/json"]
			if content == nil {
				continue // 添付のアップロード
			}
			route := pathParam.ReplaceAllString(path, ":$1")
			key := method + " " + route
			seen[key] = true
			limit := int(jsonBodyLimit(method, route))
			// いちばん長いエスケープ(BMP の外の文字のサロゲートペア)は 1 文字 12 バイト、エスケープしない UTF-8 は 4 バイト。
			escaped, plain := maxBodySize(t, content.Schema, op.OperationID, "", 12), maxBodySize(t, content.Schema, op.OperationID, "", 4)
			t.Logf("%s: escaped %d, plain %d, limit %d", key, escaped, plain, limit)
			switch {
			case limit == int(maxLargeBody):
				if plain > limit {
					t.Errorf("%s: a full body takes %d bytes without escapes, over the limit %d", key, plain, limit)
				}
			case escaped > limit:
				t.Errorf("%s: a full body takes %d bytes, over the limit %d", key, escaped, limit)
			}
			if n := maxBodyValues(content.Schema, ""); n > jsonlimit.MaxValues {
				t.Errorf("%s: a full body has %d values, over the limit %d", key, n, jsonlimit.MaxValues)
			} else {
				t.Logf("%s: values %d", key, n)
			}
			if _, larger := largerJSONBodies[key]; larger && escaped <= int(maxJSONBody) {
				t.Errorf("%s: the default limit is enough for %d bytes", key, escaped)
			}
		}
	}
	for key := range largerJSONBodies {
		if !seen[key] {
			t.Errorf("%s: no such operation in openapi", key)
		}
	}
}

// userByToken はトークンごとに違う利用者を返す。
type userByToken map[string]user.User

func (u userByToken) Verify(_ context.Context, raw string) (user.AuthSubject, error) {
	return user.NewAuthSubject(raw)
}

func (u userByToken) Resolve(_ context.Context, sub user.AuthSubject) (user.User, error) {
	return u[sub.String()], nil
}

// holdingAPI は release が閉じるまで、ルールの作成の要求を処理中のままにする API。
type holdingAPI struct {
	api.ServerInterface
	entered chan struct{}
	release chan struct{}
}

func (a holdingAPI) CreateWorkspaceRule(c *gin.Context, _ api.WorkspaceId) {
	a.entered <- struct{}{}
	<-a.release
	c.Status(http.StatusOK)
}

// 本文を持つ要求の同時処理数は、利用者ごとと全体で絞り、超えた要求は 429 で断る。大きい本文は、さらに少ない数に絞る。
func TestRouter_JSONRequestsLimited(t *testing.T) {
	small, big := `{}`, `{"name":"`+strings.Repeat("a", int(maxJSONBody))+`"}`
	for name, tc := range map[string]struct {
		body             string
		total, perUser   int
		smallStillPasses bool
	}{
		"小さい本文": {small, maxJSONRequests, maxJSONRequestsPerUser, false},
		"大きい本文": {big, maxLargeRequests, maxLargeRequestsPerUser, true},
	} {
		t.Run(name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			users := userByToken{}
			for _, n := range strings.Split("abcdefghij", "") {
				users[n] = user.User{ID: user.NewID()}
			}
			a := holdingAPI{entered: make(chan struct{}, 2*maxJSONRequests), release: make(chan struct{})}
			r := NewRouter(RouterDeps{API: a, Auth: Authenticate(users, users), SPA: testSPA})
			post := func(token, body string) *httptest.ResponseRecorder {
				return request(r, http.MethodPost, testRulesPath, token, body)
			}
			var wg sync.WaitGroup
			hold := func(token, body string) {
				wg.Go(func() {
					if w := post(token, body); w.Code != http.StatusOK {
						t.Errorf("held request: got %d %s", w.Code, w.Body.String())
						a.entered <- struct{}{}
					}
				})
				<-a.entered
			}
			for i := range tc.total {
				if i == tc.perUser {
					// 1 人が自分の枠を使い切っても、断られるのはその人だけ(続きの、ほかの利用者の要求は通る)。
					w := post("a", tc.body)
					if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
						t.Errorf("over the per-user limit: got %d %s, want 429 with Retry-After", w.Code, w.Body.String())
					}
				}
				hold(string("abcdefghi"[i/tc.perUser]), tc.body)
			}
			if w := post("j", tc.body); w.Code != http.StatusTooManyRequests {
				t.Errorf("over the process limit: got %d, want 429", w.Code)
			}
			if tc.smallStillPasses {
				hold("j", small)
			}
			close(a.release)
			wg.Wait()
			if w := post("j", tc.body); w.Code != http.StatusOK {
				t.Errorf("after release: got %d, want 200", w.Code)
			}
		})
	}
}

func (a holdingAPI) UploadTaskAttachment(c *gin.Context, _ api.WorkspaceId, _ api.TaskId) {
	a.CreateWorkspaceRule(c, api.WorkspaceId{})
}

// 添付のアップロードの同時処理数は、利用者ごとと全体で絞り、超えた要求は本文を読まずに 429 で断る。
func TestRouter_UploadsLimited(t *testing.T) {
	gin.SetMode(gin.TestMode)
	users := userByToken{}
	for i := range maxUploads + 1 {
		users[strconv.Itoa(i)] = user.User{ID: user.NewID()}
	}
	a := holdingAPI{entered: make(chan struct{}, maxUploads+1), release: make(chan struct{})}
	r := NewRouter(RouterDeps{API: a, Auth: Authenticate(users, users), SPA: testSPA})
	post := func(token string) (*httptest.ResponseRecorder, *watchedBody) {
		body := &watchedBody{ReadCloser: io.NopCloser(filler(1 << 20))}
		req := httptest.NewRequest(http.MethodPost, testTaskPath+"/attachments", body)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w, body
	}
	rejected := func(name, token string) {
		t.Helper()
		w, body := post(token)
		if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
			t.Errorf("%s: got %d %s, want 429 with Retry-After", name, w.Code, w.Body.String())
		}
		if body.got.n != 0 {
			t.Errorf("%s: read %d bytes of the body", name, body.got.n)
		}
	}
	var wg sync.WaitGroup
	for i := range maxUploads {
		if i == maxUploadsPerUser {
			// 1 人が自分の枠を使い切っても、断られるのはその人だけ(続きの、ほかの利用者の要求は通る)。
			rejected("over the per-user limit", "0")
		}
		wg.Go(func() {
			if w, _ := post(strconv.Itoa(i / maxUploadsPerUser)); w.Code != http.StatusOK {
				t.Errorf("held upload: got %d %s", w.Code, w.Body.String())
				a.entered <- struct{}{}
			}
		})
		<-a.entered
	}
	rejected("over the process limit", strconv.Itoa(maxUploads))
	close(a.release)
	wg.Wait()
	if w, _ := post(strconv.Itoa(maxUploads)); w.Code != http.StatusOK {
		t.Errorf("after release: got %d, want 200", w.Code)
	}
}

// 未登録でも呼べるのは、自分を登録する POST /api/session だけ。
func TestRouter_OnlySessionAllowsUnregistered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := NewRouter(RouterDeps{API: sessionAPI{}, Auth: Authenticate(fakeVerifier{}, fakeResolver{err: domain.ErrNotFound}), Events: func(*gin.Context) {}, SPA: testSPA})
	for _, route := range r.Routes() {
		if !strings.HasPrefix(route.Path, "/api/") {
			continue
		}
		want := http.StatusForbidden
		if route.Method == http.MethodPost && route.Path == sessionRoute {
			want = http.StatusOK
		}
		if w := doMethod(r, route.Method, route.Path, "Bearer good"); w.Code != want {
			t.Errorf("%s %s: got %d, want %d", route.Method, route.Path, w.Code, want)
		}
	}
}

type sessionAPI struct{ api.ServerInterface }

func (sessionAPI) PostSession(c *gin.Context) { c.Status(http.StatusOK) }
