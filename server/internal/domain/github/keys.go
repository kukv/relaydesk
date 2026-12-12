package github

import (
	"regexp"
	"strings"

	"github.com/kukv/relaydesk/server/internal/domain/task"
)

// keyPattern はタスク ID の形。前後の境界は ExtractKeys で確かめる(Go の正規表現は先読みを持たない)。
var keyPattern = regexp.MustCompile(`[A-Za-z][A-Za-z0-9]{1,9}-[1-9][0-9]*`)

// MaxLinkedTasks は 1 つのプルリクエストを自動で紐づけるタスクの数の上限。本文に大量のキーを書いた PR で、
// 多くのタスクを一度に紐づけて動かせないようにする。
const MaxLinkedTasks = 10

// ExtractKeys は文章からタスク ID(TM-42)を探す。前が英数字でない位置から始まるものだけを取り、
// 番号は先頭が 0 でない数字の連なり全体とする(TM-420 は TM-420、TM-042 は取らない)。大文字にして
// task.ParseKey を通し、重複は除いて出てきた順に、MaxLinkedTasks 件まで返す。
func ExtractKeys(texts ...string) []task.Key {
	keys := []task.Key{}
	seen := map[string]bool{}
	for _, text := range texts {
		for _, loc := range keyPattern.FindAllStringIndex(text, -1) {
			if loc[0] > 0 && isAlnum(text[loc[0]-1]) {
				continue
			}
			k, err := task.ParseKey(strings.ToUpper(text[loc[0]:loc[1]]))
			if err != nil || seen[k.String()] {
				continue
			}
			seen[k.String()] = true
			keys = append(keys, k)
			if len(keys) == MaxLinkedTasks {
				return keys
			}
		}
	}
	return keys
}

func isAlnum(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}
