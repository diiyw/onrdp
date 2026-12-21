// Package winsession describes a RustDesk Windows desktop selection.
package winsession

import (
	"encoding/json"
	"strconv"
	"sync/atomic"

	"onrdp/internal/i18n"
)

type Session struct {
	SID  string `json:"sid"`
	Name string `json:"name"`
}

// Prompt is immutable after publication. A reconnect or revised list invalidates
// earlier answers, even if Windows has reused the same session number.
type Prompt struct {
	ID       uint64
	Sessions []Session
}

var nextID atomic.Uint64

func Parse(raw string) (*Prompt, error) {
	p := &Prompt{ID: nextID.Add(1)}
	if len(raw) > 256<<10 || json.Unmarshal([]byte(raw), &p.Sessions) != nil || !p.Valid() {
		return nil, i18n.NewError("Windows 会话列表无效")
	}
	return p, nil
}

func (p *Prompt) Valid() bool {
	if p.ID == 0 || len(p.Sessions) == 0 || len(p.Sessions) > 256 {
		return false
	}
	seen := make(map[string]bool, len(p.Sessions))
	for _, s := range p.Sessions {
		n, err := strconv.ParseUint(s.SID, 10, 32)
		if err != nil || strconv.FormatUint(n, 10) != s.SID || seen[s.SID] || len(s.Name) > 1024 {
			return false
		}
		seen[s.SID] = true
	}
	return true
}

func (p *Prompt) Find(sid string) (Session, bool) {
	for _, s := range p.Sessions {
		if s.SID == sid {
			return s, true
		}
	}
	return Session{}, false
}
