package imap

import (
	"errors"
	"testing"
	"time"
)

func TestIsAuthError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "qq auth failed", err: errors.New("imap: NO [AUTHENTICATIONFAILED] Login fail. Account is abnormal"), want: true},
		{name: "gmail invalid credentials", err: errors.New("imap: NO [ALERT] Invalid credentials (Failure)"), want: true},
		{name: "gmail web login required", err: errors.New("Please log in via your web browser"), want: true},
		{name: "empty password", err: errors.New("密码为空，无法认证"), want: true},
		{name: "transient eof", err: errors.New("IMAP 登录失败 (a@qq.com): unexpected EOF"), want: false},
		{name: "transient timeout", err: errors.New("i/o timeout"), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isAuthError(tt.err); got != tt.want {
				t.Fatalf("isAuthError(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

func TestNextRetryDelay(t *testing.T) {
	base := 3 * time.Minute
	if got := nextRetryDelay(base, 0); got != 3*time.Minute {
		t.Fatalf("err=0: got %v, want 3m", got)
	}
	if got := nextRetryDelay(base, 1); got != 3*time.Minute {
		t.Fatalf("err=1 (clamped to base 3m): got %v, want 3m", got)
	}
	if got := nextRetryDelay(base, 2); got != 5*time.Minute {
		t.Fatalf("err=2: got %v, want 5m", got)
	}
	if got := nextRetryDelay(base, 3); got != 15*time.Minute {
		t.Fatalf("err=3: got %v, want 15m", got)
	}
	if got := nextRetryDelay(base, 10); got != 30*time.Minute {
		t.Fatalf("err=10 (capped at 30m): got %v, want 30m", got)
	}
}

func TestFormatAccountIdentity(t *testing.T) {
	if got := formatAccountIdentity("94449786@qq.com", "94449786@qq.com"); got != "94449786@qq.com" {
		t.Fatalf("got %q, want 94449786@qq.com", got)
	}
	if got := formatAccountIdentity("alice", "alice@example.com"); got != "alice@alice@example.com" {
		t.Fatalf("got %q", got)
	}
}
