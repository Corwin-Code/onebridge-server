package service

import (
	"context"
	"errors"
	"strings"
	"time"
)

const webInactivity = 30 * 24 * time.Hour

type previousSessionDeadline struct{}
type slidingSessions interface {
	StoreSlidingRefresh(context.Context, string, *RefreshTokenData, time.Duration, time.Time) error
	CheckSession(context.Context, string, int64, bool, time.Duration) (bool, error)
	EndSession(context.Context, string) error
	EndUserSessions(context.Context, int64) error
	RefreshFamily(context.Context, string) (string, error)
}

func (s *AuthService) ManagedConsole() bool {
	return s != nil && s.cfg != nil && s.cfg.OneBridge.Enabled
}

func (s *AuthService) sliding() slidingSessions {
	if !s.ManagedConsole() {
		return nil
	}
	backend, _ := s.refreshTokenCache.(slidingSessions)
	return backend
}
func (s *AuthService) CheckSession(ctx context.Context, claims *JWTClaims, active bool) error {
	cache := s.sliding()
	if cache == nil {
		return nil
	}
	if claims.SessionID == "" {
		return ErrTokenRevoked
	}
	ok, err := cache.CheckSession(ctx, claims.SessionID, claims.UserID, active, webInactivity)
	if err != nil {
		return ErrServiceUnavailable
	}
	if !ok {
		return ErrTokenRevoked
	}
	return nil
}

// Background status checks and inbox polling may observe a session but cannot
// keep an unattended browser signed in. Visible interaction has its own heartbeat.
func IsSessionActivity(method, path string) bool {
	if method == "GET" && (path == "/api/v1/client/announcements" || path == "/api/v1/client/notifications") {
		return false
	}
	if path == "/api/v1/auth/me" || path == "/api/v1/client/session/capabilities" {
		return false
	}
	if strings.HasPrefix(path, "/api/support/") || strings.HasPrefix(path, "/api/admin/support/") {
		return method == "POST" && !strings.HasSuffix(path, "/read")
	}
	return true
}

func (s *AuthService) LogoutSession(ctx context.Context, access, refresh string) error {
	cache := s.sliding()
	if cache == nil {
		if refresh == "" {
			return nil
		}
		return s.RevokeRefreshToken(ctx, refresh)
	}
	families := map[string]bool{}
	if access != "" {
		claims, e := s.parseToken(access)
		if claims != nil && (e == nil || errors.Is(e, ErrTokenExpired)) && claims.SessionID != "" {
			families[claims.SessionID] = true
		}
	}
	if strings.HasPrefix(refresh, refreshTokenPrefix) {
		family, e := cache.RefreshFamily(ctx, hashToken(refresh))
		if e != nil {
			return e
		}
		if family != "" {
			families[family] = true
		}
	}
	for id := range families {
		if e := s.RevokeSessionFamily(ctx, id); e != nil {
			return e
		}
	}
	return nil
}
