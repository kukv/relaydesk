package httpapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	appgithub "github.com/kukv/relaydesk/server/internal/app/github"
)

const webhookSecret = "s3cret"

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
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST(webhookRoute, NewGitHubWebhook(webhookSecret, store, func() time.Time { return webhookNow }))
	req := httptest.NewRequest(http.MethodPost, webhookRoute, bytes.NewReader(body))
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
	if d.ID != "d-1" || d.Event != "pull_request" || !bytes.Equal(d.Payload, body) || !d.ReceivedAt.Equal(webhookNow) {
		t.Errorf("delivery = %+v", d)
	}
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
