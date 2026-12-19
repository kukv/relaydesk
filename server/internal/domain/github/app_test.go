package github_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/github"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

func TestParseAppName(t *testing.T) {
	got, err := github.ParseAppName(" relaydesk-your-org ")
	if err != nil || got != "relaydesk-your-org" {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, raw := range []string{"", "   ", strings.Repeat("a", 35), strings.Repeat("あ", 35)} {
		if _, err := github.ParseAppName(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%q: want ErrValidation, got %v", raw, err)
		}
	}
	for _, raw := range []string{strings.Repeat("a", 34), strings.Repeat("あ", 34)} {
		if _, err := github.ParseAppName(raw); err != nil {
			t.Errorf("%q: unexpected error %v", raw, err)
		}
	}
}

// 持ち主はアカウントの ID で比べる(アカウント名は変えられ、空いた名前は別の人が取れる)。
func TestApp_SameOwner(t *testing.T) {
	app := github.App{Owner: github.Account{ID: 9, Login: "your-org"}}
	if !app.SameOwner(github.App{Owner: github.Account{ID: 9, Login: "renamed"}}) {
		t.Error("same id with another login: want the same owner")
	}
	if app.SameOwner(github.App{Owner: github.Account{ID: 10, Login: "your-org"}}) {
		t.Error("same login with another id: want another owner")
	}
}

// Refreshed は GitHub で変えられる値(スラッグ・名前・URL・client ID・持ち主のログイン名)だけを from の値にし、登録の値
// (登録 ID・ワークスペース・App ID・用途・持ち主の ID と種類)は残す。
func TestApp_Refreshed(t *testing.T) {
	app := github.App{
		Registration: github.AppRegistrationID(uuid.New()), WorkspaceID: workspace.ID(uuid.New()), AppID: 123,
		Slug: "your-app", Name: "your-app", HTMLURL: "https://github.example/apps/your-app", ClientID: "Iv1.old",
		Owner:   github.Account{ID: 9, Login: "your-org", Type: github.AccountOrganization},
		Purpose: github.PurposeImplementer,
	}
	from := github.App{
		Registration: github.AppRegistrationID(uuid.New()), WorkspaceID: workspace.ID(uuid.New()), AppID: 999,
		Slug: "renamed", Name: "Renamed", HTMLURL: "https://github.example/apps/renamed", ClientID: "Iv1.new",
		Owner:   github.Account{ID: 10, Login: "renamed-org", Type: github.AccountUser},
		Purpose: github.PurposeReviewer,
	}
	want := app
	want.Slug, want.Name, want.HTMLURL, want.ClientID, want.Owner.Login = from.Slug, from.Name, from.HTMLURL, from.ClientID, from.Owner.Login
	if got := app.Refreshed(from); got != want {
		t.Errorf("Refreshed = %+v, want %+v", got, want)
	}
}

func TestParseLogin(t *testing.T) {
	for _, raw := range []string{"your-org", "a", strings.Repeat("a", 39)} {
		got, err := github.ParseLogin(raw)
		if err != nil || got != raw {
			t.Errorf("%q: got %q, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"-org", "your_org", strings.Repeat("a", 40), ""} {
		if _, err := github.ParseLogin(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%q: want ErrValidation, got %v", raw, err)
		}
	}
}

func TestAppRegistrationID(t *testing.T) {
	id, err := github.NewAppRegistrationID()
	if err != nil {
		t.Fatal(err)
	}
	back, err := github.ParseAppRegistrationID(id.String())
	if err != nil || back != id {
		t.Fatalf("round trip: %v, %v", back, err)
	}
	if _, err := github.ParseAppRegistrationID("nope"); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("want ErrValidation, got %v", err)
	}
}

func TestNewManifest(t *testing.T) {
	id, err := github.NewAppRegistrationID()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(github.NewManifest("https://example.com", id, "relaydesk-your-org"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	hook, _ := m["hook_attributes"].(map[string]any)
	if hook["url"] != "https://example.com/webhooks/github/"+id.String() || hook["active"] != true {
		t.Errorf("hook_attributes = %v", hook)
	}
	if m["redirect_url"] != "https://example.com/github/app-created" {
		t.Errorf("redirect_url = %v", m["redirect_url"])
	}
	if m["name"] != "relaydesk-your-org" || m["url"] != "https://example.com" {
		t.Errorf("name/url = %v / %v", m["name"], m["url"])
	}
	if m["public"] != false || m["request_oauth_on_install"] != false {
		t.Errorf("public=%v request_oauth_on_install=%v", m["public"], m["request_oauth_on_install"])
	}
	wantPerm := map[string]any{
		"pull_requests": "write", "checks": "read", "statuses": "read", "metadata": "read", "contents": "write", "actions": "read", "issues": "read",
	}
	if !reflect.DeepEqual(m["default_permissions"], wantPerm) {
		t.Errorf("default_permissions = %v", m["default_permissions"])
	}
	wantEvents := []any{"pull_request", "pull_request_review", "check_suite", "status"}
	if !reflect.DeepEqual(m["default_events"], wantEvents) {
		t.Errorf("default_events = %v", m["default_events"])
	}
}

// エージェントがブランチを push して PR を作るため contents は書き込み、CI の様子を読むため actions は読み取り。
// .github/workflows/ を変えられないよう workflows は与えない。
func TestDefaultManifestPermissions(t *testing.T) {
	raw, err := json.Marshal(github.NewManifest("https://example.com", github.AppRegistrationID{}, "relaydesk"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Perm map[string]string `json:"default_permissions"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.Perm["contents"] != "write" || m.Perm["actions"] != "read" {
		t.Errorf("default_permissions = %v, want contents: write と actions: read", m.Perm)
	}
	if m.Perm["issues"] != "read" {
		t.Errorf("default_permissions = %v, want issues: read", m.Perm)
	}
	if _, ok := m.Perm["workflows"]; ok {
		t.Errorf("default_permissions = %v, workflows を与えない", m.Perm)
	}
}

// レビュー用の App はレビューを書くだけなので、push・CI の権限も Webhook も持たない。
func TestNewReviewerManifest(t *testing.T) {
	id, err := github.NewAppRegistrationID()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(github.NewReviewerManifest("https://example.com", id, "relaydesk-reviewer"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	wantPerm := map[string]any{"pull_requests": "write", "contents": "read", "metadata": "read"}
	if !reflect.DeepEqual(m["default_permissions"], wantPerm) {
		t.Errorf("default_permissions = %v, want %v", m["default_permissions"], wantPerm)
	}
	if perm, _ := m["default_permissions"].(map[string]any); perm["issues"] != nil {
		t.Errorf("default_permissions = %v, レビュー用の App には issues を与えない", perm)
	}
	hook, _ := m["hook_attributes"].(map[string]any)
	if u, _ := hook["url"].(string); u == "" || hook["active"] != false {
		t.Errorf("hook_attributes = %v", hook)
	}
	if !reflect.DeepEqual(m["default_events"], []any{}) {
		t.Errorf("default_events = %v, want []", m["default_events"])
	}
	if want := github.NewManifest("https://example.com", id, "x").RedirectURL; m["redirect_url"] != want {
		t.Errorf("redirect_url = %v, want %s", m["redirect_url"], want)
	}
	if m["name"] != "relaydesk-reviewer" || m["url"] != "https://example.com" || m["public"] != false {
		t.Errorf("name/url/public = %v / %v / %v", m["name"], m["url"], m["public"])
	}
}

func TestParseAppPurpose(t *testing.T) {
	for raw, want := range map[string]github.AppPurpose{"implementer": github.PurposeImplementer, "reviewer": github.PurposeReviewer} {
		if got, err := github.ParseAppPurpose(raw); err != nil || got != want {
			t.Errorf("%q: got %q, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"", "x"} {
		if _, err := github.ParseAppPurpose(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%q: want ErrValidation, got %v", raw, err)
		}
	}
}

func TestManifestURL(t *testing.T) {
	tests := []struct {
		name  string
		typ   github.AccountType
		org   string
		state string
		want  string
	}{
		{"organization", github.AccountOrganization, "your-org", "s1", "https://github.com/organizations/your-org/settings/apps/new?state=s1"},
		{"user", github.AccountUser, "", "s1", "https://github.com/settings/apps/new?state=s1"},
		{"state is encoded", github.AccountUser, "", "a b&c", "https://github.com/settings/apps/new?state=a+b%26c"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := github.ManifestURL("https://github.com", tt.typ, tt.org, tt.state); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAppOwns(t *testing.T) {
	app := github.App{Owner: github.Account{ID: 10, Login: "your-org", Type: github.AccountOrganization}}
	if !app.Owns(github.Installation{AccountID: 10}) {
		t.Error("same account should be owned")
	}
	if app.Owns(github.Installation{AccountID: 11}) {
		t.Error("different account should not be owned")
	}
	// 持ち主の ID が無い App は、ID の無いインストールも持たない。
	if (github.App{}).Owns(github.Installation{}) {
		t.Error("an app without owner id should own nothing")
	}
}

func TestMissingGrants(t *testing.T) {
	full := github.AppGrants{
		Permissions: map[string]string{"pull_requests": "write", "checks": "read", "statuses": "read", "metadata": "read", "contents": "write", "actions": "read", "issues": "read"},
		Events:      []string{"pull_request", "pull_request_review", "check_suite", "status"},
	}
	if got := github.MissingGrants(github.PurposeImplementer, full); got == nil || len(got) != 0 {
		t.Errorf("full: got %#v, want empty non-nil", got)
	}
	weak := github.AppGrants{Permissions: map[string]string{"pull_requests": "write", "contents": "read", "metadata": "read"}, Events: []string{"pull_request"}}
	want := []string{"actions:read", "checks:read", "contents:write", "issues:read", "statuses:read", "event:check_suite", "event:pull_request_review", "event:status"}
	if got := github.MissingGrants(github.PurposeImplementer, weak); !slices.Equal(got, want) {
		t.Errorf("weak: got %v, want %v", got, want)
	}
	// レビュー用: pull_requests:write・metadata:read・contents:read だけ。write は read を満たす。イベントは要らない
	rev := github.AppGrants{Permissions: map[string]string{"pull_requests": "write", "metadata": "read", "contents": "write"}}
	if got := github.MissingGrants(github.PurposeReviewer, rev); got == nil || len(got) != 0 {
		t.Errorf("reviewer: got %#v, want empty non-nil", got)
	}
	// read は write を満たさない(レビュー用の pull_requests:write が read だけ)
	revWeak := github.AppGrants{Permissions: map[string]string{"pull_requests": "read", "metadata": "read", "contents": "read"}}
	if got := github.MissingGrants(github.PurposeReviewer, revWeak); !slices.Equal(got, []string{"pull_requests:write"}) {
		t.Errorf("reviewerWeak: got %v", got)
	}
}

func TestWebhookURL(t *testing.T) {
	reg := github.AppRegistrationID(uuid.MustParse("01900000-0000-7000-8000-000000000001"))
	if got := github.WebhookURL("https://rd.example", reg); got != "https://rd.example/webhooks/github/01900000-0000-7000-8000-000000000001" {
		t.Errorf("got %s", got)
	}
	if m := github.NewManifest("https://rd.example", reg, "x"); m.HookAttributes.URL != github.WebhookURL("https://rd.example", reg) {
		t.Errorf("manifest hook url = %s", m.HookAttributes.URL)
	}
}

func TestParseAppID(t *testing.T) {
	for _, raw := range []int64{0, -1} {
		if _, err := github.ParseAppID(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%d: want ErrValidation, got %v", raw, err)
		}
	}
	for _, raw := range []int64{1, 123456} {
		if got, err := github.ParseAppID(raw); err != nil || got != raw {
			t.Errorf("%d: got %d, %v", raw, got, err)
		}
	}
}

func TestParsePrivateKeyInput(t *testing.T) {
	for _, raw := range []string{"", "  \n", strings.Repeat("a", 16385)} {
		if _, err := github.ParsePrivateKeyInput(raw); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("len %d: want ErrValidation, got %v", len(raw), err)
		}
	}
	got, err := github.ParsePrivateKeyInput("  -----BEGIN RSA PRIVATE KEY-----\nabc\n  ")
	if err != nil || got != "-----BEGIN RSA PRIVATE KEY-----\nabc" {
		t.Errorf("got %q, %v", got, err)
	}
	if _, err := github.ParsePrivateKeyInput(strings.Repeat("a", 16384)); err != nil {
		t.Errorf("16384 bytes: unexpected %v", err)
	}
}
