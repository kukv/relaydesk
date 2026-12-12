package appproject

import "time"

// SetNow はテストで現在時刻を固定する。
func (s *Service) SetNow(now func() time.Time) { s.now = now }
