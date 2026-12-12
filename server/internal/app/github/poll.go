package appgithub

import "context"

// Poller は Webhook の予備のポーリング。インストールごとのポーリングに作り直すまで、何もしない(worker にも配線
// しない)。
type Poller struct{}

func NewPoller() *Poller { return &Poller{} }

// Poll は何もしない。
func (p *Poller) Poll(context.Context) error { return nil }
