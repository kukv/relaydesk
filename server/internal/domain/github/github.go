// Package github は GitHub 連携のドメインモデル(インストール・リポジトリ・プルリクエストの状態と変化・
// レビュー・CI・タスク ID の検索)。外部とのやり取りは持たず、観測した値から状態と変化を求める。
package github

import (
	"errors"
	"fmt"
	"time"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/workspace"
)

// ErrRateLimited は GitHub の API の呼び出しの上限に達したこと(429、または残りが 0 の 403・Retry-After つきの 403)。
var ErrRateLimited = errors.New("github api rate limited")

// ErrRejected は GitHub の API が要求を受け付けなかったこと(404 と呼び出しの上限以外の 4xx)。
var ErrRejected = errors.New("github api rejected the request")

// InstallationID は GitHub App のインストールの ID(GitHub が採番する)。
type InstallationID int64

// RepositoryID は GitHub のリポジトリの ID(GitHub が採番する)。
type RepositoryID int64

// AccountType はインストール先のアカウントの種類。
type AccountType string

const (
	AccountUser         AccountType = "User"
	AccountOrganization AccountType = "Organization"
)

func ParseAccountType(raw string) (AccountType, error) {
	switch a := AccountType(raw); a {
	case AccountUser, AccountOrganization:
		return a, nil
	}
	return "", fmt.Errorf("%w: unknown account type %q", domain.ErrValidation, raw)
}

func (a AccountType) IsUser() bool         { return a == AccountUser }
func (a AccountType) IsOrganization() bool { return a == AccountOrganization }

// Installation は 1 つのワークスペースに結ばれた GitHub App のインストール。
type Installation struct {
	ID          InstallationID
	WorkspaceID workspace.ID
	Account     string
	AccountType AccountType
	// Registration は、このインストールの App の登録。AccountID は、インストール先のアカウントの ID。
	Registration AppRegistrationID
	AccountID    int64
}

// Repository はインストールで見えるリポジトリ(GitHub から読んだ値。relaydesk には保存しない)。
type Repository struct {
	ID       RepositoryID
	FullName string
	Private  bool
	URL      string
	// PushedAt はリポジトリの最後の push の時刻(ポーリングの対象を絞る)。
	PushedAt time.Time
}
