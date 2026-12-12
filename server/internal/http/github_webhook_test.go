package httpapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

const webhookSecret = "s3cret"

// webhookReg・webhookWS は webhookSecret を持つ登録とそのワークスペース。
var (
	webhookReg = github.AppRegistrationID(uuid.MustParse("01938a3c-0000-7000-8000-00000000000a"))
	webhookWS  = workspace.ID(uuid.MustParse("01938a3c-0000-7000-8000-0000000000aa"))
)

// fakeKeys は登録ごとの Webhook の secret とワークスペース。無い登録は ErrNotFound、err があればそれで失敗する。
type fakeKeys struct {
	keys map[github.AppRegistrationID]fakeKey
	err  error
}

type fakeKey struct {
	secret string
	ws     workspace.ID
}

func (f fakeKeys) WebhookKey(_ context.Context, id github.AppRegistrationID) ([]byte, workspace.ID, error) {
	if f.err != nil {
		return nil, workspace.ID{}, f.err
	}
	k, ok := f.keys[id]
	if !ok {
		return nil, workspace.ID{}, fmt.Errorf("%w: github app", domain.ErrNotFound)
	}
	return []byte(k.secret), k.ws, nil
}

var oneKey = fakeKeys{keys: map[github.AppRegistrationID]fakeKey{webhookReg: {webhookSecret, webhookWS}}}

type fakeDeliveries struct {
	got   []appgithub.Delivery
	fresh bool
	err   error
}

func (f *fakeDeliveries) InsertDelivery(_ context.Context, d appgithub.Delivery) (bool, error) {
	f.got = append(f.got, d)
	return f.fresh, f.err
}

func sign(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

var webhookNow = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

func postWebhook(t *testing.T, store DeliveryStore, event, delivery, signature string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	return postWebhookTo(t, oneKey, "/webhooks/github/"+webhookReg.String(), store, event, delivery, signature, body)
}

func postWebhookTo(t *testing.T, keys WebhookKeys, path string, store DeliveryStore, event, delivery, signature string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST(webhookRoute, NewGitHubWebhook(keys, store, func() time.Time { return webhookNow }))
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	if event != "" {
		req.Header.Set("X-GitHub-Event", event)
	}
	if delivery != "" {
		req.Header.Set("X-GitHub-Delivery", delivery)
	}
	if signature != "" {
		req.Header.Set("X-Hub-Signature-256", signature)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestWebhook_ValidSignatureStored(t *testing.T) {
	store := &fakeDeliveries{fresh: true}
	body := []byte(`{"action":"opened"}`)
	w := postWebhook(t, store, "pull_request", "d-1", sign(webhookSecret, body), body)
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", w.Code)
	}
	if len(store.got) != 1 {
		t.Fatalf("stored %d, want 1", len(store.got))
	}
	d := store.got[0]
	if d.ID != webhookReg.String()+":d-1" || d.Event != "pull_request" || d.Registration != webhookReg || d.Workspace != webhookWS ||
		!bytes.Equal(d.Payload, body) || !d.ReceivedAt.Equal(webhookNow) {
		t.Errorf("delivery = %+v", d)
	}
}

// App ごとの URL で、その App の secret の署名だけを受ける。別の App の URL・無い登録・UUID でない登録は、どれも
// 同じ本文の 401 で保存しない。同じ配信の再送は 202 で行は 1 つ(配信の表で重複を弾く)。
func TestGitHubWebhook_PerApp(t *testing.T) {
	regB := github.AppRegistrationID(uuid.MustParse("01938a3c-0000-7000-8000-00000000000b"))
	wsB := workspace.ID(uuid.MustParse("01938a3c-0000-7000-8000-0000000000bb"))
	keys := fakeKeys{keys: map[github.AppRegistrationID]fakeKey{webhookReg: {webhookSecret, webhookWS}, regB: {"other-secret", wsB}}}
	body := []byte(`{"action":"opened"}`)
	sigA := sign(webhookSecret, body)
	store := &dedupDeliveries{}

	for range 2 {
		if w := postWebhookTo(t, keys, "/webhooks/github/"+webhookReg.String(), store, "pull_request", "d-1", sigA, body); w.Code != http.StatusAccepted {
			t.Fatalf("A: status = %d, want 202", w.Code)
		}
	}
	if len(store.rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(store.rows))
	}
	if d := store.rows[0]; d.ID != webhookReg.String()+":d-1" || d.Registration != webhookReg || d.Workspace != webhookWS {
		t.Errorf("stored = %+v", d)
	}

	var bodies []string
	for name, path := range map[string]string{
		"another app": "/webhooks/github/" + regB.String(),
		"unknown":     "/webhooks/github/" + uuid.NewString(),
		"not a uuid":  "/webhooks/github/not-a-uuid",
	} {
		w := postWebhookTo(t, keys, path, store, "pull_request", "d-2", sigA, body)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s: status = %d, want 401", name, w.Code)
		}
		bodies = append(bodies, w.Body.String())
	}
	for _, b := range bodies[1:] {
		if b != bodies[0] {
			t.Errorf("401 bodies differ: %q vs %q", bodies[0], b)
		}
	}
	if len(store.rows) != 1 {
		t.Errorf("rows after rejected deliveries = %d, want 1", len(store.rows))
	}
}

// 登録の secret を読めない(DB の失敗)なら 500。
func TestGitHubWebhook_KeyError(t *testing.T) {
	body := []byte(`{}`)
	w := postWebhookTo(t, fakeKeys{err: errors.New("db down")}, "/webhooks/github/"+webhookReg.String(), &fakeDeliveries{fresh: true},
		"status", "d-1", sign(webhookSecret, body), body)
	if w.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", w.Code)
	}
}

// dedupDeliveries は配信 ID で重複を弾く受信の箱。
type dedupDeliveries struct{ rows []appgithub.Delivery }

func (f *dedupDeliveries) InsertDelivery(_ context.Context, d appgithub.Delivery) (bool, error) {
	for _, r := range f.rows {
		if r.ID == d.ID {
			return false, nil
		}
	}
	f.rows = append(f.rows, d)
	return true, nil
}

func TestWebhook_BadSignature(t *testing.T) {
	body := []byte(`{}`)
	for name, sig := range map[string]string{
		"missing":   "",
		"wrong":     sign("other", body),
		"sha1":      "sha1=" + hex.EncodeToString(bytes.Repeat([]byte{1}, 20)),
		"not hex":   "sha256=zz",
		"no prefix": hex.EncodeToString(bytes.Repeat([]byte{1}, 32)),
	} {
		t.Run(name, func(t *testing.T) {
			store := &fakeDeliveries{fresh: true}
			w := postWebhook(t, store, "pull_request", "d-1", sig, body)
			if w.Code != http.StatusUnauthorized {
				t.Errorf("status = %d, want 401", w.Code)
			}
			if len(store.got) != 0 {
				t.Error("store was called")
			}
		})
	}
}

// 登録の secret が空なら、空の鍵で作った署名も受けない(空の鍵は誰でも署名を作れる)。
func TestWebhook_EmptySecretRejected(t *testing.T) {
	body := []byte(`{}`)
	keys := fakeKeys{keys: map[github.AppRegistrationID]fakeKey{webhookReg: {"", webhookWS}}}
	store := &fakeDeliveries{fresh: true}
	w := postWebhookTo(t, keys, "/webhooks/github/"+webhookReg.String(), store, "pull_request", "d-1", sign("", body), body)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", w.Code)
	}
	if len(store.got) != 0 {
		t.Error("store was called")
	}
}

func TestWebhook_IgnoredEvent(t *testing.T) {
	body := []byte(`{}`)
	for _, ev := range []string{"ping", "push", ""} {
		store := &fakeDeliveries{fresh: true}
		w := postWebhook(t, store, ev, "d-1", sign(webhookSecret, body), body)
		if w.Code != http.StatusNoContent {
			t.Errorf("%q: status = %d, want 204", ev, w.Code)
		}
		if len(store.got) != 0 {
			t.Errorf("%q: store was called", ev)
		}
	}
}

func TestWebhook_PollEventRejected(t *testing.T) {
	store := &fakeDeliveries{fresh: true}
	body := []byte(`{}`)
	w := postWebhook(t, store, "poll", "poll:1", sign(webhookSecret, body), body)
	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", w.Code)
	}
	if len(store.got) != 0 {
		t.Error("store was called")
	}
}

func TestWebhook_Duplicate(t *testing.T) {
	store := &fakeDeliveries{fresh: false}
	body := []byte(`{}`)
	w := postWebhook(t, store, "status", "d-1", sign(webhookSecret, body), body)
	if w.Code != http.StatusAccepted {
		t.Errorf("status = %d, want 202", w.Code)
	}
}

func TestWebhook_StoreError(t *testing.T) {
	store := &fakeDeliveries{err: errors.New("db down")}
	body := []byte(`{}`)
	w := postWebhook(t, store, "status", "d-1", sign(webhookSecret, body), body)
	if w.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", w.Code)
	}
}

func TestWebhook_TooLarge(t *testing.T) {
	store := &fakeDeliveries{fresh: true}
	body := bytes.Repeat([]byte("a"), webhookMaxBytes+1)
	w := postWebhook(t, store, "pull_request", "d-1", sign(webhookSecret, body), body)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413", w.Code)
	}
	if len(store.got) != 0 {
		t.Error("store was called")
	}
}

func TestWebhook_NoDeliveryID(t *testing.T) {
	store := &fakeDeliveries{fresh: true}
	body := []byte(`{}`)
	w := postWebhook(t, store, "pull_request", "", sign(webhookSecret, body), body)
	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
	if len(store.got) != 0 {
		t.Error("store was called")
	}
}
