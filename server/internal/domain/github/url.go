package github

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/kukv/relaydesk/server/internal/domain"
)

// ParsePullRequestURL は {webURL}/{owner}/{repo}/pull/{n} の形の URL から "owner/repo" と番号を取り出す。
// 末尾の /files などと ?・# 以降は無視する。ホストが webURL と違う・形が違う・番号が 1 以上の 10 進数でない・
// owner が英数字と - _ でない(_ は Enterprise Managed Users の名前)・repo が英数字と . _ - でない(. と .. も)ときは
// ErrValidation。owner/repo は GitHub の API の URL の道にそのまま入れるので、名前に使えない文字を通さない。
func ParsePullRequestURL(webURL, raw string) (fullName string, number int, err error) {
	invalid := fmt.Errorf("%w: pull request url must look like %s/owner/repo/pull/1", domain.ErrValidation, strings.TrimRight(webURL, "/"))
	base, err := url.Parse(webURL)
	if err != nil {
		return "", 0, invalid
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Scheme != base.Scheme || u.Host != base.Host {
		return "", 0, invalid
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 4 || !isOwnerName(parts[0]) || !isRepoName(parts[1]) || parts[2] != "pull" {
		return "", 0, invalid
	}
	for _, c := range parts[3] {
		if c < '0' || c > '9' {
			return "", 0, invalid
		}
	}
	n, convErr := strconv.Atoi(parts[3])
	if convErr != nil || n < 1 {
		return "", 0, invalid
	}
	return parts[0] + "/" + parts[1], n, nil
}

func isOwnerName(s string) bool { return onlyNameChars(s, "-_") }

func isRepoName(s string) bool { return s != "." && s != ".." && onlyNameChars(s, "-_.") }

// onlyNameChars は s が空でなく、英数字と extra の文字だけでできているか。
func onlyNameChars(s, extra string) bool {
	for i := range len(s) {
		if !isAlnum(s[i]) && strings.IndexByte(extra, s[i]) < 0 {
			return false
		}
	}
	return s != ""
}
