package restapi

import (
	"context"
	"net/http"
	"testing"
	"time"

	"searchengine/internal/domain"
)

func TestSessionStore_CreateThenValidSucceeds(t *testing.T) {
	s := newSessionStore()
	ctx := context.Background()
	if err := s.CreateSession(ctx, "tok-1", time.Now().Add(time.Hour), domain.RoleAdmin, ""); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	valid, role, userID, err := s.ValidSession(ctx, "tok-1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !valid {
		t.Error("expected a freshly created session to be valid")
	}
	if role != domain.RoleAdmin || userID != "" {
		t.Errorf("expected role=%q userID=\"\", got role=%q userID=%q", domain.RoleAdmin, role, userID)
	}
}

// TestSessionStore_CreateThenValidSucceeds_UserRole mirrors the admin-role
// case above for a regular-user session, proving role and userID both
// round trip through the in-memory fallback store too.
func TestSessionStore_CreateThenValidSucceeds_UserRole(t *testing.T) {
	s := newSessionStore()
	ctx := context.Background()
	if err := s.CreateSession(ctx, "tok-user", time.Now().Add(time.Hour), domain.RoleUser, "user_alice"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	valid, role, userID, err := s.ValidSession(ctx, "tok-user")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !valid {
		t.Error("expected a freshly created session to be valid")
	}
	if role != domain.RoleUser || userID != "user_alice" {
		t.Errorf("expected role=%q userID=%q, got role=%q userID=%q", domain.RoleUser, "user_alice", role, userID)
	}
}

func TestSessionStore_ValidUnknownTokenReportsFalse(t *testing.T) {
	s := newSessionStore()
	valid, role, userID, err := s.ValidSession(context.Background(), "never-issued")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if valid {
		t.Error("expected an unknown token to be invalid")
	}
	if role != "" || userID != "" {
		t.Errorf("expected empty role/userID for an unknown token, got role=%q userID=%q", role, userID)
	}
}

// TestSessionStore_ExpiredSessionReportsInvalidAndIsForgotten proves a
// session past its TTL reports invalid and is evicted from the store.
func TestSessionStore_ExpiredSessionReportsInvalidAndIsForgotten(t *testing.T) {
	s := newSessionStore()
	ctx := context.Background()
	token := "tok-expired"
	if err := s.CreateSession(ctx, token, time.Now().Add(-time.Second), domain.RoleAdmin, ""); err != nil { // already expired
		t.Fatalf("unexpected error: %v", err)
	}

	valid, _, _, err := s.ValidSession(ctx, token)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if valid {
		t.Error("expected an expired session to be invalid")
	}
	s.mu.Lock()
	_, stillPresent := s.sessions[token]
	s.mu.Unlock()
	if stillPresent {
		t.Error("expected the expired session to be removed from the store")
	}
}

func TestSessionStore_RevokeInvalidatesSession(t *testing.T) {
	s := newSessionStore()
	ctx := context.Background()
	token := "tok-revoke"
	if err := s.CreateSession(ctx, token, time.Now().Add(time.Hour), domain.RoleAdmin, ""); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := s.RevokeSession(ctx, token); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	valid, _, _, err := s.ValidSession(ctx, token)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if valid {
		t.Error("expected a revoked session to be invalid")
	}
}

// TestSessionStore_RevokeSessionsForUserInvalidatesOnlyThatUsersSessions
// mirrors sqlrepo's TestSession_RevokeSessionsForUserInvalidatesOnlyThatUsersSessions
// for the in-memory fallback store: both of one user's sessions are
// revoked, while a different user's session and an admin session (userID
// "") are left untouched.
func TestSessionStore_RevokeSessionsForUserInvalidatesOnlyThatUsersSessions(t *testing.T) {
	s := newSessionStore()
	ctx := context.Background()
	for _, c := range []struct {
		token, role, userID string
	}{
		{"tok-target-1", domain.RoleUser, "user_target"},
		{"tok-target-2", domain.RoleAdmin, "user_target"},
		{"tok-other", domain.RoleUser, "user_other"},
		{"tok-admin", domain.RoleAdmin, ""},
	} {
		if err := s.CreateSession(ctx, c.token, time.Now().Add(time.Hour), c.role, c.userID); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	}

	if err := s.RevokeSessionsForUser(ctx, "user_target"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	for _, tok := range []string{"tok-target-1", "tok-target-2"} {
		if valid, _, _, err := s.ValidSession(ctx, tok); err != nil {
			t.Fatalf("unexpected error: %v", err)
		} else if valid {
			t.Errorf("expected %q to be revoked", tok)
		}
	}
	for _, tok := range []string{"tok-other", "tok-admin"} {
		if valid, _, _, err := s.ValidSession(ctx, tok); err != nil {
			t.Fatalf("unexpected error: %v", err)
		} else if !valid {
			t.Errorf("expected %q to remain valid", tok)
		}
	}
}

// TestSessionStore_RevokeSessionsForUserUnknownUserIsNotAnError mirrors
// TestSessionStore_RevokeInvalidatesSession's "no-op on unknown" shape:
// revoking a userID with no live sessions is not an error.
func TestSessionStore_RevokeSessionsForUserUnknownUserIsNotAnError(t *testing.T) {
	s := newSessionStore()
	if err := s.RevokeSessionsForUser(context.Background(), "never-logged-in"); err != nil {
		t.Errorf("unexpected error revoking an unknown user: %v", err)
	}
}

// TestSafeNext covers safeNext's open-redirect guard: empty, "/", a
// same-site path, and the off-site forms browsers will follow -- "//host",
// "/\host" (backslash resolves like forward slash), "\\", and an absolute
// URL. Rejecting any second char that's "/" or "\" outright (matching
// CodeQL's go/bad-redirect-check) is deliberately more conservative than
// url.Parse alone requires.
func TestSafeNext(t *testing.T) {
	cases := []struct {
		name string
		next string
		want string
	}{
		{"empty falls back to /admin", "", "/admin"},
		{"bare slash is safe", "/", "/"},
		{"same-site path is safe", "/admin/jobs", "/admin/jobs"},
		{"protocol-relative // is rejected", "//evil.example", "/admin"},
		{"backslash after slash is rejected", "/\\evil.example", "/admin"},
		{"backslash-prefixed path is rejected", "/\\evil.com", "/admin"},
		{"double-backslash is rejected", "/\\\\evil.com", "/admin"},
		{"absolute URL is rejected", "https://evil.example/", "/admin"},
		{"relative path without leading slash is rejected", "evil.example", "/admin"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := safeNext(tc.next); got != tc.want {
				t.Errorf("safeNext(%q) = %q, want %q", tc.next, got, tc.want)
			}
		})
	}
}

func TestRandomToken_ProducesDistinctNonEmptyTokens(t *testing.T) {
	a := randomToken()
	b := randomToken()
	if a == "" || b == "" {
		t.Error("expected non-empty tokens")
	}
	if a == b {
		t.Error("expected two calls to produce distinct tokens")
	}
}

func TestLoginLimiter_UnknownKeyIsNotLocked(t *testing.T) {
	l := newLoginLimiter()
	if _, locked := l.locked("1.2.3.4", time.Now()); locked {
		t.Error("expected a key with no history to not be locked")
	}
}

func TestLoginLimiter_LocksOutAfterMaxAttempts(t *testing.T) {
	l := newLoginLimiter()
	now := time.Now()
	for i := 0; i < loginMaxAttempts; i++ {
		l.recordFailure("1.2.3.4", now)
		if _, locked := l.locked("1.2.3.4", now); locked {
			t.Fatalf("expected no lockout before crossing loginMaxAttempts, at failure %d", i+1)
		}
	}
	l.recordFailure("1.2.3.4", now) // the failure that crosses the threshold
	wait, locked := l.locked("1.2.3.4", now)
	if !locked {
		t.Fatal("expected a lockout after crossing loginMaxAttempts")
	}
	if wait != loginBaseLockout {
		t.Errorf("expected the first lockout to be loginBaseLockout, got %v", wait)
	}
}

func TestLoginLimiter_LockoutExpires(t *testing.T) {
	l := newLoginLimiter()
	now := time.Now()
	for i := 0; i <= loginMaxAttempts; i++ {
		l.recordFailure("1.2.3.4", now)
	}
	if _, locked := l.locked("1.2.3.4", now.Add(loginBaseLockout+time.Second)); locked {
		t.Error("expected the lockout to have expired")
	}
}

func TestLoginLimiter_BackoffGrowsAndCapsAtMaxLockout(t *testing.T) {
	l := newLoginLimiter()
	now := time.Now()
	// Cross the threshold, then keep failing within the lockout, far past
	// what it'd take to exceed loginMaxLockout without capping.
	for i := 0; i < loginMaxAttempts+20; i++ {
		l.recordFailure("1.2.3.4", now)
	}
	wait, locked := l.locked("1.2.3.4", now)
	if !locked {
		t.Fatal("expected still locked out")
	}
	if wait > loginMaxLockout {
		t.Errorf("expected backoff capped at loginMaxLockout (%v), got %v", loginMaxLockout, wait)
	}
	if wait <= loginBaseLockout {
		t.Errorf("expected backoff to have grown past the base lockout, got %v", wait)
	}
}

func TestLoginLimiter_WindowResetsAfterExpiry(t *testing.T) {
	l := newLoginLimiter()
	start := time.Now()
	for i := 0; i < loginMaxAttempts; i++ {
		l.recordFailure("1.2.3.4", start)
	}
	// One more failure, long after the window expired -- must start a
	// fresh window (reset to 1), not cross the threshold.
	later := start.Add(loginAttemptWindow + time.Minute)
	l.recordFailure("1.2.3.4", later)
	if _, locked := l.locked("1.2.3.4", later); locked {
		t.Error("expected a failure in a fresh window to not immediately lock out")
	}
}

func TestLoginLimiter_SuccessClearsFailureHistory(t *testing.T) {
	l := newLoginLimiter()
	now := time.Now()
	for i := 0; i < loginMaxAttempts; i++ {
		l.recordFailure("1.2.3.4", now)
	}
	l.recordSuccess("1.2.3.4")
	l.recordFailure("1.2.3.4", now) // would be failure #1 of a fresh window
	if _, locked := l.locked("1.2.3.4", now); locked {
		t.Error("expected recordSuccess to have cleared the prior failure count")
	}
}

func TestLoginLimiter_KeysAreIndependent(t *testing.T) {
	l := newLoginLimiter()
	now := time.Now()
	for i := 0; i <= loginMaxAttempts; i++ {
		l.recordFailure("1.2.3.4", now)
	}
	if _, locked := l.locked("5.6.7.8", now); locked {
		t.Error("expected a different key to be unaffected by another key's lockout")
	}
}

func TestClientIP_PrefersXRealIP(t *testing.T) {
	r := &http.Request{Header: http.Header{"X-Real-Ip": []string{"203.0.113.5"}}, RemoteAddr: "127.0.0.1:9999"}
	if got := clientIP(r); got != "203.0.113.5" {
		t.Errorf("expected X-Real-IP to win, got %q", got)
	}
}

func TestClientIP_FallsBackToRemoteAddr(t *testing.T) {
	r := &http.Request{Header: http.Header{}, RemoteAddr: "192.0.2.1:1234"}
	if got := clientIP(r); got != "192.0.2.1:1234" {
		t.Errorf("expected RemoteAddr fallback, got %q", got)
	}
}
