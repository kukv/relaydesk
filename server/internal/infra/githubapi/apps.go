package githubapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
)

// Endpoints は GitHub の API と画面の URL。テストで差し替えるためのもの。
type Endpoints struct {
	APIURL, WebURL string
}

// ConvertedSecrets は Manifest の変換で GitHub が 1 度だけ返す App の秘密。
type ConvertedSecrets struct {
	ClientSecret  string
	PrivateKey    string
	WebhookSecret string
}

// Apps はワークスペースの App ごとのクライアントを持つ。登録 ID ごとにクライアントを使い回し、インストールの
// トークンも使い回す。
type Apps struct {
	ep   Endpoints
	http *http.Client
	now  func() time.Time

	mu      sync.Mutex
	clients map[github.AppRegistrationID]*Client
}

func NewApps(ep Endpoints, httpClient *http.Client, now func() time.Time) *Apps {
	return &Apps{
		ep:      Endpoints{APIURL: strings.TrimRight(ep.APIURL, "/"), WebURL: strings.TrimRight(ep.WebURL, "/")},
		http:    httpClient,
		now:     now,
		clients: map[github.AppRegistrationID]*Client{},
	}
}

// ForApp は App のクライアントを返す。同じ登録 ID で AppID も同じなら前のクライアントを返し、違えば作り直す。
// 秘密鍵の PEM(PKCS#1 と PKCS#8)を読めなければエラー。
func (a *Apps) ForApp(app github.App, privateKeyPEM string) (*Client, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if c, ok := a.clients[app.Registration]; ok && c.appID == app.AppID {
		return c, nil
	}
	c, err := newAppClient(a.ep, a.http, a.now, app.AppID, privateKeyPEM)
	if err != nil {
		return nil, err
	}
	a.clients[app.Registration] = c
	return c, nil
}

// Forget は登録 ID のクライアントを捨てる(登録を消したとき)。
func (a *Apps) Forget(reg github.AppRegistrationID) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.clients, reg)
}

// ConvertManifest は Manifest の流れで受けた code を App の情報と秘密に換える。認証は要らない。返す App の
// Registration と WorkspaceID は空。GitHub が code を受けない(404・422)か、結果が欠けている(App の ID・スラッグ・
// 持ち主の ID・Webhook のシークレットが無い、秘密鍵を読めない)なら domain.ErrValidation。
// code は 1 度だけ使える秘密なので、エラーの文に入れない。
func (a *Apps) ConvertManifest(ctx context.Context, code string) (github.App, ConvertedSecrets, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.ep.APIURL+"/app-manifests/"+url.PathEscape(code)+"/conversions", nil)
	if err != nil {
		return github.App{}, ConvertedSecrets{}, errors.New("convert app manifest: build request")
	}
	var out struct {
		ID            int64  `json:"id"`
		Slug          string `json:"slug"`
		Name          string `json:"name"`
		HTMLURL       string `json:"html_url"`
		ClientID      string `json:"client_id"`
		ClientSecret  string `json:"client_secret"`
		WebhookSecret string `json:"webhook_secret"`
		PEM           string `json:"pem"`
		Owner         struct {
			ID    int64  `json:"id"`
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"owner"`
	}
	if _, err := send(a.http, req, &out); err != nil {
		var se *statusError
		if errors.As(err, &se) {
			if se.status == http.StatusNotFound || se.status == http.StatusUnprocessableEntity {
				return github.App{}, ConvertedSecrets{}, fmt.Errorf("%w: invalid or expired manifest code (status %d)", domain.ErrValidation, se.status)
			}
			return github.App{}, ConvertedSecrets{}, fmt.Errorf("convert app manifest: status %d", se.status)
		}
		// 通信のエラー(*url.Error)は URL を、つまり code を含むので、中身だけを包む。
		var ue *url.Error
		if errors.As(err, &ue) {
			return github.App{}, ConvertedSecrets{}, fmt.Errorf("convert app manifest: %w", ue.Err)
		}
		return github.App{}, ConvertedSecrets{}, fmt.Errorf("convert app manifest: %w", err)
	}
	// 欠けた結果を保存すると、配信の署名も API の認証もできない App になる。値は秘密なので、エラーの文には欄の名前だけを出す。
	switch {
	case out.ID <= 0:
		return github.App{}, ConvertedSecrets{}, fmt.Errorf("%w: conversion result has no app id", domain.ErrValidation)
	case out.Slug == "":
		return github.App{}, ConvertedSecrets{}, fmt.Errorf("%w: conversion result has no app slug", domain.ErrValidation)
	case out.Owner.ID <= 0:
		return github.App{}, ConvertedSecrets{}, fmt.Errorf("%w: conversion result has no owner id", domain.ErrValidation)
	case out.WebhookSecret == "":
		return github.App{}, ConvertedSecrets{}, fmt.Errorf("%w: conversion result has no webhook secret", domain.ErrValidation)
	}
	if _, err := parsePrivateKey(out.PEM); err != nil {
		return github.App{}, ConvertedSecrets{}, fmt.Errorf("%w: conversion result has no readable private key", domain.ErrValidation)
	}
	ownerType, err := github.ParseAccountType(out.Owner.Type)
	if err != nil {
		return github.App{}, ConvertedSecrets{}, err
	}
	app := github.App{
		AppID: out.ID, Slug: out.Slug, Name: out.Name, HTMLURL: out.HTMLURL, ClientID: out.ClientID,
		Owner: github.Account{ID: out.Owner.ID, Login: out.Owner.Login, Type: ownerType},
	}
	return app, ConvertedSecrets{ClientSecret: out.ClientSecret, PrivateKey: out.PEM, WebhookSecret: out.WebhookSecret}, nil
}
