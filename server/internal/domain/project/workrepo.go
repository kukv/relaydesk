package project

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/access"
)

const maxWorkRepoDescriptionLength = 200

// sandboxImagePattern はサンドボックスのコンテナイメージの参照の形(空白を含まず、最大 255 文字)。
var sandboxImagePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,254}$`)

// WorkRepositoryID は作業するリポジトリの登録の ID(relaydesk が採番する。GitHub のリポジトリの ID とは別)。
type WorkRepositoryID uuid.UUID

// NewWorkRepositoryID は時刻順に並ぶ UUIDv7 の ID を返す。
func NewWorkRepositoryID() WorkRepositoryID {
	return WorkRepositoryID(uuid.Must(uuid.NewV7()))
}

func (id WorkRepositoryID) String() string {
	return uuid.UUID(id).String()
}

// NewWorkRepoDescription は作業するリポジトリの説明を作る。前後の空白を除いて 1〜200 文字(rune で数える)。
func NewWorkRepoDescription(raw string) (string, error) {
	d := strings.TrimSpace(raw)
	if n := utf8.RuneCountInString(d); n < 1 || n > maxWorkRepoDescriptionLength {
		return "", fmt.Errorf("%w: work repository description must be 1-%d characters", domain.ErrValidation, maxWorkRepoDescriptionLength)
	}
	return d, nil
}

// NewSandboxImage はサンドボックスのコンテナイメージを作る。空なら既定のイメージを使う意味。
func NewSandboxImage(raw string) (string, error) {
	if raw != "" && !sandboxImagePattern.MatchString(raw) {
		return "", fmt.Errorf("%w: sandbox image must match %s", domain.ErrValidation, sandboxImagePattern)
	}
	return raw, nil
}

// WorkRepository はプロジェクトのエージェントが作業してよい GitHub のリポジトリ。GitHubRepositoryID と
// InstallationID は、登録したときに GitHub から読んだ値(InstallationID と FullName は、App を作り直した・入れ直した後に
// エージェントが使うときに読み直す)。GitHub でリポジトリが消えても登録は残す。
// Description は NewWorkRepoDescription、SandboxImage は NewSandboxImage で作った値(空は既定のイメージ)。
type WorkRepository struct {
	ID                 WorkRepositoryID
	ProjectID          ID
	GitHubRepositoryID int64
	FullName           string
	InstallationID     int64
	Description        string
	SandboxImage       string
}

// NewWorkRepository はスコープのプロジェクトに作業するリポジトリを作る。PermProjectManage が要る。
// イメージを空以外にできるのはワークスペースの管理者だけ(任意のイメージはサンドボックスで動くコードを決めるため)。
func NewWorkRepository(ps access.ProjectScope, githubID int64, fullName string, installationID int64, desc, image string) (WorkRepository, error) {
	if err := ps.Require(access.PermProjectManage); err != nil {
		return WorkRepository{}, err
	}
	if err := requireImageAdmin(ps, "", image); err != nil {
		return WorkRepository{}, err
	}
	return WorkRepository{
		ID: NewWorkRepositoryID(), ProjectID: ID(ps.ProjectID()), GitHubRepositoryID: githubID, FullName: fullName,
		InstallationID: installationID, Description: desc, SandboxImage: image,
	}, nil
}

// Update は説明とイメージを変えたコピーを返す。PermProjectManage が要る。イメージを変える(空にするのも含む)
// のはワークスペースの管理者だけで、同じ値のままなら管理者でなくても通る。
func (w WorkRepository) Update(ps access.ProjectScope, desc, image string) (WorkRepository, error) {
	if err := w.requireManage(ps); err != nil {
		return WorkRepository{}, err
	}
	if err := requireImageAdmin(ps, w.SandboxImage, image); err != nil {
		return WorkRepository{}, err
	}
	w.Description, w.SandboxImage = desc, image
	return w, nil
}

// CanDelete は ps がこの登録を消せるかを確かめる。PermProjectManage が要る。
func (w WorkRepository) CanDelete(ps access.ProjectScope) error {
	return w.requireManage(ps)
}

// requireManage は別のプロジェクトのスコープを、存在を漏らさないよう ErrNotFound で拒んでから PermProjectManage を確かめる。
func (w WorkRepository) requireManage(ps access.ProjectScope) error {
	if ps.ProjectID() != uuid.UUID(w.ProjectID) {
		return fmt.Errorf("%w: work repository", domain.ErrNotFound)
	}
	return ps.Require(access.PermProjectManage)
}

// requireImageAdmin はイメージが from から to に変わるとき、ワークスペースの管理者でなければ ErrForbidden を返す。
func requireImageAdmin(ps access.ProjectScope, from, to string) error {
	if from != to && !ps.Workspace().Role().IsAdmin() {
		return fmt.Errorf("%w: only workspace admins can change the sandbox image", domain.ErrForbidden)
	}
	return nil
}

// LinksByKeyFrom は、タスクのキーを書いただけのプルリクエストを、作者を問わずにこのプロジェクトのタスクへ紐づけてよいかを
// 返す。公開なら GitHub のどのリポジトリでもよい。非公開なら、GitHub のリポジトリ githubRepo がこのプロジェクトの作業する
// リポジトリ(登録 repos)のときだけ。偽のときは、リポジトリに書き込める作者のものだけを紐づける(対象リポジトリに書けない
// 人が、キーを書くだけで非公開のタスクを動かしたり、キーがあるかを知ったりしないように)。
func (p Project) LinksByKeyFrom(repos []WorkRepository, githubRepo int64) bool {
	return p.Visibility.IsPublic() || slices.ContainsFunc(repos, func(w WorkRepository) bool {
		return w.ProjectID == p.ID && w.GitHubRepositoryID == githubRepo
	})
}
