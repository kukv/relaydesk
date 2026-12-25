package githubapi

import (
	"bytes"
	"context"
	"encoding/json"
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

// ForApp は App のクライアントを返す。同じ登録 ID で AppID も秘密鍵の PEM も同じなら前のクライアントを返し、どちらかが
// 違えば(鍵の入れ替えを含む)作り直す。秘密鍵の PEM(PKCS#1 と PKCS#8)を読めなければエラー。
func (a *Apps) ForApp(app github.App, privateKeyPEM string) (*Client, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if c, ok := a.clients[app.Registration]; ok && c.appID == app.AppID && c.pem == privateKeyPEM {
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
// 持ち主の ID が無い、秘密鍵を読めない)なら domain.ErrValidation。Webhook のシークレットは、Webhook を使わない App では
// 返らないことがあるので、無ければ空のまま返す(要るかは呼び出し側が確かめる)。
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
	// 欠けた結果を保存すると、API の認証ができない App になる。値は秘密なので、エラーの文には欄の名前だけを出す。
	switch {
	case out.ID <= 0:
		return github.App{}, ConvertedSecrets{}, fmt.Errorf("%w: conversion result has no app id", domain.ErrValidation)
	case out.Slug == "":
		return github.App{}, ConvertedSecrets{}, fmt.Errorf("%w: conversion result has no app slug", domain.ErrValidation)
	case out.Owner.ID <= 0:
		return github.App{}, ConvertedSecrets{}, fmt.Errorf("%w: conversion result has no owner id", domain.ErrValidation)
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

// errKeyMismatch は、GitHub が App の JWT を受けない(401)か App が無い(404)、または読んだ App の ID が違うこと。
var errKeyMismatch = fmt.Errorf("%w: app id and private key do not match", domain.ErrValidation)

// appJWTFor は App の ID と秘密鍵の PEM で、キャッシュしない使い捨てのクライアントを作り、その JWT を返す。鍵を読めなければ
// domain.ErrValidation(鍵の中身を含む元のエラーは包まない)。
func (a *Apps) appJWTFor(appID int64, privateKeyPEM string) (string, error) {
	c, err := newAppClient(a.ep, a.http, a.now, appID, privateKeyPEM)
	if err != nil {
		return "", fmt.Errorf("%w: unreadable private key", domain.ErrValidation)
	}
	return c.appJWT()
}

// sendWithAppJWT は App の JWT をつけて req を送る。401・404 は errKeyMismatch、それ以外の失敗はステータスだけを入れた
// エラーにする(鍵も JWT も本文の文も入れない)。responseError の分類(github.ErrRateLimited・github.ErrRejected)は残す。
func (a *Apps) sendWithAppJWT(op string, req *http.Request, jwtStr string, out any) error {
	req.Header.Set("Authorization", "Bearer "+jwtStr)
	if _, err := send(a.http, req, out); err != nil {
		var se *statusError
		if errors.As(err, &se) {
			if se.status == http.StatusUnauthorized || se.status == http.StatusNotFound {
				return errKeyMismatch
			}
			for _, kind := range []error{github.ErrRateLimited, github.ErrRejected} {
				if errors.Is(err, kind) {
					return fmt.Errorf("%s: %w: status %d", op, kind, se.status)
				}
			}
			return fmt.Errorf("%s: status %d", op, se.status)
		}
		// 通信のエラー(*url.Error)は URL を含むので、ConvertManifest と同じく中身だけを包む。
		var ue *url.Error
		if errors.As(err, &ue) {
			return fmt.Errorf("%s: %w", op, ue.Err)
		}
		return fmt.Errorf("%s: %w", op, err)
	}
	return nil
}

// appJSON は GET /app の応答のうち、App の登録に使う値。
type appJSON struct {
	ID       int64  `json:"id"`
	Slug     string `json:"slug"`
	Name     string `json:"name"`
	HTMLURL  string `json:"html_url"`
	ClientID string `json:"client_id"`
	Owner    struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"owner"`
}

// toDomain は App ID appID の App として読んだ応答を App にする。Registration・WorkspaceID・Purpose と、
// 検証していない Owner は空。ID が違う、スラッグか名前が無い、URL が画面のリンクにできる http(s) のものでないなら
// domain.ErrValidation。
func (a appJSON) toDomain(appID int64) (github.App, error) {
	if a.ID != appID {
		return github.App{}, errKeyMismatch
	}
	if a.Slug == "" || a.Name == "" {
		return github.App{}, fmt.Errorf("%w: github app has no slug or name", domain.ErrValidation)
	}
	if u, err := url.Parse(a.HTMLURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return github.App{}, fmt.Errorf("%w: github app has no usable html_url", domain.ErrValidation)
	}
	return github.App{AppID: a.ID, Slug: a.Slug, Name: a.Name, HTMLURL: a.HTMLURL, ClientID: a.ClientID}, nil
}

// Inspect は App の ID と秘密鍵の PEM で既存の App を読む(GET /app)。キャッシュしない使い捨てのクライアントで呼ぶ。返す
// App は AppID・Slug・Name・HTMLURL・ClientID・Owner だけを入れ、Registration・WorkspaceID・Purpose は空。鍵を読めない、
// GitHub が JWT を受けない(401・404)、読んだ値を登録に使えない(appJSON.toDomain、持ち主の種類が未知)なら domain.ErrValidation。
func (a *Apps) Inspect(ctx context.Context, appID int64, privateKeyPEM string) (github.App, github.AppGrants, error) {
	jwtStr, err := a.appJWTFor(appID, privateKeyPEM)
	if err != nil {
		return github.App{}, github.AppGrants{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.ep.APIURL+"/app", nil)
	if err != nil {
		return github.App{}, github.AppGrants{}, errors.New("inspect github app: build request")
	}
	var out struct {
		appJSON
		Permissions map[string]string `json:"permissions"`
		Events      []string          `json:"events"`
	}
	if err := a.sendWithAppJWT("inspect github app", req, jwtStr, &out); err != nil {
		return github.App{}, github.AppGrants{}, err
	}
	app, err := out.toDomain(appID)
	if err != nil {
		return github.App{}, github.AppGrants{}, err
	}
	ownerType, err := github.ParseAccountType(out.Owner.Type)
	if err != nil {
		return github.App{}, github.AppGrants{}, err
	}
	app.Owner = github.Account{ID: out.Owner.ID, Login: out.Owner.Login, Type: ownerType}
	return app, github.AppGrants{Permissions: out.Permissions, Events: out.Events}, nil
}

// SetWebhook は App の ID と秘密鍵の PEM で、App の Webhook の URL と秘密を設定する(PATCH /app/hook/config)。キャッシュ
// しない使い捨てのクライアントで呼ぶ。鍵を読めない、GitHub が JWT を受けない(401・404)なら domain.ErrValidation。
// 応答は秘密を含むので読まない。
func (a *Apps) SetWebhook(ctx context.Context, appID int64, privateKeyPEM string, hookURL, secret string) error {
	jwtStr, err := a.appJWTFor(appID, privateKeyPEM)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(struct { //nolint:gosec // G117: GitHub に送る Webhook の秘密で、ログにもエラーにも出さない。
		URL         string `json:"url"`
		Secret      string `json:"secret"`
		ContentType string `json:"content_type"`
		InsecureSSL string `json:"insecure_ssl"`
	}{URL: hookURL, Secret: secret, ContentType: "json", InsecureSSL: "0"})
	if err != nil {
		return errors.New("set github app webhook: encode body")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, a.ep.APIURL+"/app/hook/config", bytes.NewReader(payload))
	if err != nil {
		return errors.New("set github app webhook: build request")
	}
	req.Header.Set("Content-Type", "application/json")
	return a.sendWithAppJWT("set github app webhook", req, jwtStr, nil)
}
