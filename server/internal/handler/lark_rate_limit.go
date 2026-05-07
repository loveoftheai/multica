package handler

import (
	"strings"
	"sync"
	"time"
)

const larkVerificationResolveCooldown = 60 * time.Second

type larkVerificationLimiter struct {
	mu   sync.Mutex
	last map[string]time.Time
	now  func() time.Time
}

func newLarkVerificationLimiter() *larkVerificationLimiter {
	return &larkVerificationLimiter{
		last: make(map[string]time.Time),
		now:  time.Now,
	}
}

func (l *larkVerificationLimiter) allow(identifier string) bool {
	if l == nil {
		return true
	}

	key := strings.ToLower(strings.TrimSpace(identifier))
	if key == "" {
		return true
	}

	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()

	if last, ok := l.last[key]; ok && now.Sub(last) < larkVerificationResolveCooldown {
		return false
	}

	l.last[key] = now
	l.pruneLocked(now)
	return true
}

func (l *larkVerificationLimiter) pruneLocked(now time.Time) {
	if len(l.last) < 1024 {
		return
	}
	for key, last := range l.last {
		if now.Sub(last) >= larkVerificationResolveCooldown {
			delete(l.last, key)
		}
	}
}
