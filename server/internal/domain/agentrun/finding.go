package agentrun

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/kukv/relaydesk/server/internal/domain"
)

const (
	maxFindings        = 30
	maxFindingBodySize = 1_500
)

// Severity は指摘の重さ。must は直すべき、optional は任意。
type Severity string

const (
	SeverityMust     Severity = "must"
	SeverityOptional Severity = "optional"
)

func ParseSeverity(raw string) (Severity, error) {
	switch s := Severity(raw); s {
	case SeverityMust, SeverityOptional:
		return s, nil
	}
	return "", fmt.Errorf("%w: invalid finding severity %q", domain.ErrValidation, raw)
}

func (s Severity) IsMust() bool     { return s == SeverityMust }
func (s Severity) IsOptional() bool { return s == SeverityOptional }

// Finding はレビューの指摘 1 件。Path はリポジトリの中の相対パス、Line は 1 以上の行。
type Finding struct {
	Path     string
	Line     int
	Body     string
	Severity Severity
}

// NewFindings はレビューの指摘 raw を検証して返す。0〜30 件。Path は空でない相対パス(絶対パスと「..」を含まない)で、
// 制御文字とバッククォートを含まない(パスは GitHub のレビューの本文と修正の依頼の文に `パス` の形で並べる)。Line は 1 以上、
// Body は空白だけでない 1〜1,500 文字、Severity は must か optional。違えば ErrValidation で、何番目の指摘かを文に入れる。
func NewFindings(raw []Finding) ([]Finding, error) {
	if len(raw) > maxFindings {
		return nil, fmt.Errorf("%w: findings must be at most %d", domain.ErrValidation, maxFindings)
	}
	for i, f := range raw {
		n := i + 1
		if err := validateFindingPath(f.Path); err != nil {
			return nil, fmt.Errorf("%w: finding %d: %v", domain.ErrValidation, n, err)
		}
		if f.Line < 1 {
			return nil, fmt.Errorf("%w: finding %d: line must be at least 1", domain.ErrValidation, n)
		}
		if strings.TrimSpace(f.Body) == "" || utf8.RuneCountInString(f.Body) > maxFindingBodySize {
			return nil, fmt.Errorf("%w: finding %d: body must be 1-%d characters", domain.ErrValidation, n, maxFindingBodySize)
		}
		if _, err := ParseSeverity(string(f.Severity)); err != nil {
			return nil, fmt.Errorf("%w: finding %d: invalid severity", domain.ErrValidation, n)
		}
	}
	return append([]Finding(nil), raw...), nil
}

func validateFindingPath(p string) error {
	if strings.TrimSpace(p) == "" {
		return fmt.Errorf("path is empty")
	}
	if strings.HasPrefix(p, "/") {
		return fmt.Errorf("path must be relative")
	}
	if strings.ContainsFunc(p, func(r rune) bool { return r == '`' || unicode.IsControl(r) }) {
		return fmt.Errorf("path must not contain control characters or backquotes")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return fmt.Errorf("path must not go up with the parent directory")
		}
	}
	return nil
}

// RunReview は run が PR に書いたレビュー 1 件の記録。GitHubReviewID は GitHub が付けたレビューの ID。
type RunReview struct {
	RunID          ID
	RepositoryID   int64
	FullName       string
	Number         int
	SHA            string
	GitHubReviewID int64
	Summary        string
	Findings       []Finding
}

// Must は「直すべき」の指摘だけを返す。
func (r RunReview) Must() []Finding {
	var out []Finding
	for _, f := range r.Findings {
		if f.Severity.IsMust() {
			out = append(out, f)
		}
	}
	return out
}

// Counts は「直すべき」と「任意」の指摘の数を返す。
func (r RunReview) Counts() (must, optional int) {
	for _, f := range r.Findings {
		if f.Severity.IsMust() {
			must++
		} else {
			optional++
		}
	}
	return must, optional
}
