package agentrun

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/kukv/relaydesk/server/internal/domain"
	"github.com/kukv/relaydesk/server/internal/domain/mention"
	"github.com/kukv/relaydesk/server/internal/domain/task"
)

const (
	minProposedSubtasks = 2
	maxProposedSubtasks = 10
	maxSubtaskBody      = 10000
)

// ProposedSubtask は提案の中の子タスク 1 つ。After は先に終える子タスクの番号(1 から。昇順)。
type ProposedSubtask struct {
	Title task.Title
	Body  task.Body
	After []int
}

// ProposedSubtaskInput は確かめる前の値。
type ProposedSubtaskInput struct {
	Title, Body string
	After       []int
}

// NewProposedSubtasks は子タスクの提案 raw を確かめる。2〜10 個で、タイトルは 1〜200 文字の 1 行、本文は 1〜10,000 文字
// (空白だけは不可)、どちらもメンションの書式を含まない。After は自分より小さい番号だけで、重複なし。返す After は昇順で、
// raw のスライスは変えない。違えば、何番目かを添えた ErrValidation。
func NewProposedSubtasks(raw []ProposedSubtaskInput) ([]ProposedSubtask, error) {
	if len(raw) < minProposedSubtasks || len(raw) > maxProposedSubtasks {
		return nil, fmt.Errorf("%w: 子タスクは %d〜%d 個にしてください", domain.ErrValidation, minProposedSubtasks, maxProposedSubtasks)
	}
	out := make([]ProposedSubtask, 0, len(raw))
	for i, in := range raw {
		n := i + 1
		title, err := task.NewTitle(in.Title)
		switch {
		case err != nil:
			return nil, fmt.Errorf("%w: %d 番目の子タスクのタイトルは 1〜200 文字にしてください", domain.ErrValidation, n)
		case strings.ContainsAny(title.String(), "\r\n"):
			return nil, fmt.Errorf("%w: %d 番目の子タスクのタイトルは 1 行にしてください", domain.ErrValidation, n)
		case len(mention.Parse(title.String())) > 0:
			return nil, fmt.Errorf("%w: %d 番目の子タスクのタイトルにメンションは書けません", domain.ErrValidation, n)
		case strings.TrimSpace(in.Body) == "" || utf8.RuneCountInString(in.Body) > maxSubtaskBody:
			return nil, fmt.Errorf("%w: %d 番目の子タスクの本文は 1〜%d 文字にしてください", domain.ErrValidation, n, maxSubtaskBody)
		case len(mention.Parse(in.Body)) > 0:
			return nil, fmt.Errorf("%w: %d 番目の子タスクの本文にメンションは書けません", domain.ErrValidation, n)
		}
		body, err := task.NewBody(in.Body)
		if err != nil {
			return nil, fmt.Errorf("%w: %d 番目の子タスクの本文は 1〜%d 文字にしてください", domain.ErrValidation, n, maxSubtaskBody)
		}
		after := slices.Clone(in.After)
		slices.Sort(after)
		for j, a := range after {
			switch {
			case a < 1 || a >= n:
				return nil, fmt.Errorf("%w: %d 番目の子タスクの after は 1〜%d の番号だけです", domain.ErrValidation, n, n-1)
			case j > 0 && after[j-1] == a:
				return nil, fmt.Errorf("%w: %d 番目の子タスクの after が重複しています", domain.ErrValidation, n)
			}
		}
		if len(after) == 0 {
			after = nil
		}
		out = append(out, ProposedSubtask{Title: title, Body: body, After: after})
	}
	return out, nil
}
