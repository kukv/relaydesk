package github

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// maxAppNameLen は GitHub の App の名前の文字数の上限。
const maxAppNameLen = 34

// maxPrivateKeyLen は秘密鍵の入力のバイト数の上限(16 KiB)。
const maxPrivateKeyLen = 16384

// loginPattern は GitHub のログイン名の形。
var loginPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)

// AppRegistrationID はワークスペースに登録した GitHub App の、relaydesk の中の ID。Webhook の URL に入る。
type AppRegistrationID uuid.UUID

// NewAppRegistrationID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewAppRegistrationID() (AppRegistrationID, error) {
	u, err := uuid.NewV7()
	if err != nil {
		return AppRegistrationID{}, fmt.Errorf("new app registration id: %w", err)
	}
	return AppRegistrationID(u), nil
}

func ParseAppRegistrationID(raw string) (AppRegistrationID, error) {
	u, err := uuid.Parse(raw)
	if err != nil {
		return AppRegistrationID{}, fmt.Errorf("%w: invalid app registration id", domain.ErrValidation)
	}
	return AppRegistrationID(u), nil
}

func (id AppRegistrationID) String() string {
	return uuid.UUID(id).String()
}

// AppPurpose はワークスペースに登録した App の用途。用途ごとに 1 つまで登録できる。
type AppPurpose string

const (
	PurposeImplementer AppPurpose = "implementer" // push・PR の作成・取り込みに使う App
	PurposeReviewer    AppPurpose = "reviewer"    // レビューを書くためだけの App
)

func ParseAppPurpose(raw string) (AppPurpose, error) {
	switch p := AppPurpose(raw); p {
	case PurposeImplementer, PurposeReviewer:
		return p, nil
	default:
		return "", fmt.Errorf("%w: invalid app purpose", domain.ErrValidation)
	}
}

func (p AppPurpose) IsReviewer() bool {
	return p == PurposeReviewer
}

// Account は GitHub のアカウント(App の持ち主)。
type Account struct {
	ID    int64
	Login string
	Type  AccountType
}

// App はワークスペースに登録した GitHub App。秘密(鍵・シークレット)は持たない。
type App struct {
	Registration AppRegistrationID
	WorkspaceID  workspace.ID
	AppID        int64
	Slug         string
	Name         string
	HTMLURL      string
	ClientID     string
	Owner        Account
	Purpose      AppPurpose
}

// Owns は、インストールが App の持ち主のアカウントのものかを返す。持ち主以外のインストールは記録しない。
// 持ち主かアカウントの ID が無い(0)なら持ち主のものとしない。
func (a App) Owns(in Installation) bool {
	return a.Owner.ID != 0 && in.AccountID != 0 && in.AccountID == a.Owner.ID
}

// SameOwner は、App の持ち主が other と同じアカウントかを返す。アカウント名は変えられるので、ID で比べる。
func (a App) SameOwner(other App) bool {
	return a.Owner.ID == other.Owner.ID
}

// Refreshed は、GitHub で変えられる値(スラッグ・名前・URL・client ID・持ち主のログイン名)を GitHub から読んだ App from の
// 値にした登録を返す。登録 ID・ワークスペース・App ID・用途と、持ち主の ID・種類は a のまま残す(持ち主が同じかは
// SameOwner で確かめてから呼ぶ)。
func (a App) Refreshed(from App) App {
	a.Slug, a.Name, a.HTMLURL, a.ClientID, a.Owner.Login = from.Slug, from.Name, from.HTMLURL, from.ClientID, from.Owner.Login
	return a
}

// Renamed は、GitHub での改名で変わる値(スラッグ・名前・URL)だけを、GitHub から読んだ同じ App from の値にした登録を返す。
// 改名していなければ a と等しい。
func (a App) Renamed(from App) App {
	a.Slug, a.Name, a.HTMLURL = from.Slug, from.Name, from.HTMLURL
	return a
}

// ParseAppName は App の名前を検証する。前後の空白を除き、1〜34 文字(rune で数える)。
func ParseAppName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if n := utf8.RuneCountInString(name); n < 1 || n > maxAppNameLen {
		return "", fmt.Errorf("%w: app name must be 1-%d characters", domain.ErrValidation, maxAppNameLen)
	}
	return name, nil
}

// ParseLogin は GitHub のログイン名(組織名)を検証する。
func ParseLogin(raw string) (string, error) {
	if !loginPattern.MatchString(raw) {
		return "", fmt.Errorf("%w: invalid github login", domain.ErrValidation)
	}
	return raw, nil
}

// Manifest は GitHub App Manifest(GitHub の項目名の JSON)。
type Manifest struct {
	Name                  string              `json:"name"`
	URL                   string              `json:"url"`
	HookAttributes        ManifestHook        `json:"hook_attributes"`
	RedirectURL           string              `json:"redirect_url"`
	Public                bool                `json:"public"`
	RequestOAuthOnInstall bool                `json:"request_oauth_on_install"`
	DefaultPermissions    ManifestPermissions `json:"default_permissions"`
	DefaultEvents         []string            `json:"default_events"`
}

// ManifestHook は Manifest の Webhook の設定。
type ManifestHook struct {
	URL    string `json:"url"`
	Active bool   `json:"active"`
}

// ManifestPermissions は Manifest の権限。プルリクエストは、紐づけたタスクを知らせるコメントとエージェントの PR の作成の
// ために書き込み、contents はエージェントのブランチの push のために書き込み、それ以外は読むだけ。.github/workflows/ を
// 変えられないよう workflows は与えない。Issues は人が選んだ Issue をタスクに取り込むために読むだけ。
// レビュー用の App には無い権限があり、空の項目は JSON に出さない。
type ManifestPermissions struct {
	PullRequests string `json:"pull_requests"`
	Checks       string `json:"checks,omitempty"`
	Statuses     string `json:"statuses,omitempty"`
	Metadata     string `json:"metadata"`
	Contents     string `json:"contents"`
	Actions      string `json:"actions,omitempty"`
	Issues       string `json:"issues,omitempty"`
}

// entries は空でない権限を JSON の欄名から要る値への map にする。欄を手で並べないので、権限を足すと照合にも入る。
// 文字列だけの struct は Marshal に失敗しない。失敗を握りつぶすと権限の照合が素通しになるので panic にする。
func (p ManifestPermissions) entries() map[string]string {
	b, err := json.Marshal(p)
	if err != nil {
		panic(fmt.Sprintf("marshal manifest permissions: %v", err))
	}
	var m map[string]string
	if err := json.Unmarshal(b, &m); err != nil {
		panic(fmt.Sprintf("unmarshal manifest permissions: %v", err))
	}
	return m
}

// NewManifest は登録 ID の App を作る Manifest を返す。publicURL は relaydesk の公開 URL(末尾の / なし)。
// installation のイベントは App に常に届くので、default_events には書かない。
func NewManifest(publicURL string, reg AppRegistrationID, name string) Manifest {
	return Manifest{
		Name:                  name,
		URL:                   publicURL,
		HookAttributes:        ManifestHook{URL: WebhookURL(publicURL, reg), Active: true},
		RedirectURL:           publicURL + "/github/app-created",
		Public:                false,
		RequestOAuthOnInstall: false,
		DefaultPermissions:    ManifestPermissions{PullRequests: "write", Checks: "read", Statuses: "read", Metadata: "read", Contents: "write", Actions: "read", Issues: "read"},
		DefaultEvents:         []string{"pull_request", "pull_request_review", "check_suite", "status"},
	}
}

// NewReviewerManifest は登録 ID のレビュー用の App を作る Manifest を返す。レビューを書く権限だけを与え、Webhook は
// 使わない(GitHub は hook_attributes の url を必須にしているので、active を false にして URL は入れる)。
func NewReviewerManifest(publicURL string, reg AppRegistrationID, name string) Manifest {
	m := NewManifest(publicURL, reg, name)
	m.HookAttributes.Active = false
	m.DefaultPermissions = ManifestPermissions{PullRequests: "write", Metadata: "read", Contents: "read"}
	m.DefaultEvents = []string{}
	return m
}

// ManifestURL は GitHub で App を作る画面の URL を返す。組織のときだけ organization を使う。
func ManifestURL(webURL string, accountType AccountType, organization, state string) string {
	q := "?state=" + url.QueryEscape(state)
	if accountType.IsOrganization() {
		return webURL + "/organizations/" + url.PathEscape(organization) + "/settings/apps/new" + q
	}
	return webURL + "/settings/apps/new" + q
}

// WebhookURL は登録 ID の App の Webhook の URL を返す。publicURL は relaydesk の公開 URL(末尾の / なし)。
func WebhookURL(publicURL string, reg AppRegistrationID) string {
	return publicURL + "/webhooks/github/" + reg.String()
}

// AppGrants は GitHub が App に与えている権限とイベント(GET /app の permissions・events)。
type AppGrants struct {
	Permissions map[string]string
	Events      []string
}

// permissionRank は権限の強さ。write は read を満たし、read は write を満たさない。知らない値は 0。
func permissionRank(level string) int {
	switch level {
	case "read":
		return 1
	case "write":
		return 2
	default:
		return 0
	}
}

// MissingGrants は、用途の Manifest が求める権限とイベントのうち、g に足りないものを返す。
// 権限は "<欄名>:<要る値>"(例 "contents:write")、イベントは "event:<名前>"。並びは権限(欄名の昇順)→ イベント(昇順)。
// 足りていれば空のスライス(nil でない)。
func MissingGrants(purpose AppPurpose, g AppGrants) []string {
	// ここで使うのは権限とイベントだけなので、公開 URL と登録 ID はダミーでよい
	var m Manifest
	if purpose.IsReviewer() {
		m = NewReviewerManifest("", AppRegistrationID{}, "")
	} else {
		m = NewManifest("", AppRegistrationID{}, "")
	}
	missing := []string{}
	// Manifest の権限を JSON 経由で map にする。欄を手で並べないので、権限を足すと照合にも入る(空の欄は omitempty で落ちる)。
	required := m.DefaultPermissions.entries()
	for _, name := range slices.Sorted(maps.Keys(required)) {
		if permissionRank(g.Permissions[name]) < permissionRank(required[name]) {
			missing = append(missing, name+":"+required[name])
		}
	}
	for _, ev := range slices.Sorted(slices.Values(m.DefaultEvents)) {
		if !slices.Contains(g.Events, ev) {
			missing = append(missing, "event:"+ev)
		}
	}
	return missing
}

// ParseAppID は GitHub の App ID を検証する。1 以上でなければならない。
func ParseAppID(raw int64) (int64, error) {
	if raw < 1 {
		return 0, fmt.Errorf("%w: invalid github app id", domain.ErrValidation)
	}
	return raw, nil
}

// ParsePrivateKeyInput は利用者が入れた秘密鍵の文字列を検証する。前後の空白を除き、空でなく 16384 バイト以下。
// PEM として読めるかは見ない(infra が見る)。エラーの文に鍵の中身は入れない。
func ParsePrivateKeyInput(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "" {
		return "", fmt.Errorf("%w: private key is required", domain.ErrValidation)
	}
	if len(key) > maxPrivateKeyLen {
		return "", fmt.Errorf("%w: private key is too large", domain.ErrValidation)
	}
	return key, nil
}
