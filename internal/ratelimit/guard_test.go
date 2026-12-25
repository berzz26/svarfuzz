package ratelimit

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestBudgetCaps(t *testing.T) {
	g, ctx := NewGuard(context.Background(), Config{
		RPS:         1000,
		MaxRequests: 2,
		MaxChars:    20,
		BaseBackoff: 5 * time.Millisecond,
	})

	if err := g.Acquire(ctx, 10); err != nil {
		t.Fatalf("acquire 1 failed: %v", err)
	}
	if err := g.Acquire(ctx, 10); err != nil {
		t.Fatalf("acquire 2 failed: %v", err)
	}
	if err := g.Acquire(ctx, 1); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded on request cap, got %v", err)
	}

	req, chars := g.Stats()
	if req != 2 || chars != 20 {
		t.Fatalf("unexpected stats: req=%d chars=%d", req, chars)
	}

	g2, ctx2 := NewGuard(context.Background(), Config{
		RPS:         1000,
		MaxRequests: 10,
		MaxChars:    15,
		BaseBackoff: 5 * time.Millisecond,
	})
	if err := g2.Acquire(ctx2, 10); err != nil {
		t.Fatalf("g2 acquire 1 failed: %v", err)
	}
	if err := g2.Acquire(ctx2, 6); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded on char cap, got %v", err)
	}
	req2, chars2 := g2.Stats()
	if req2 != 1 || chars2 != 10 {
		t.Fatalf("expected request slot refund on char cap failure, got req=%d chars=%d", req2, chars2)
	}
}

func TestFatal402CancelsContextWithZeroRetries(t *testing.T) {
	g, ctx := NewGuard(context.Background(), Config{
		RPS:         1000,
		MaxRequests: 10,
		MaxChars:    100,
		BaseBackoff: 5 * time.Millisecond,
	})

	calls := 0
	err := g.DoWithRetry(ctx, 3, func(context.Context) (int, int, error) {
		calls++
		return http.StatusPaymentRequired, 0, nil
	})
	if !errors.Is(err, ErrFatalAPIStatus) {
		t.Fatalf("expected ErrFatalAPIStatus, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected 1 call (zero retries on 402), got %d", calls)
	}
	if ctx.Err() == nil {
		t.Fatalf("expected guard context to be cancelled on 402")
	}
	if err := g.Acquire(ctx, 1); !errors.Is(err, ErrFatalAPIStatus) {
		t.Fatalf("expected subsequent Acquire to fail with ErrFatalAPIStatus, got %v", err)
	}
}

func TestRetry429Succeeds(t *testing.T) {
	g, ctx := NewGuard(context.Background(), Config{
		RPS:         1000,
		MaxRequests: 10,
		MaxChars:    100,
		BaseBackoff: 5 * time.Millisecond,
	})

	calls := 0
	err := g.DoWithRetry(ctx, 3, func(context.Context) (int, int, error) {
		calls++
		if calls < 3 {
			return http.StatusTooManyRequests, 0, nil
		}
		return http.StatusOK, 0, nil
	})
	if err != nil {
		t.Fatalf("expected retry to succeed, got %v", err)
	}
	if calls != 3 {
		t.Fatalf("expected 3 calls, got %d", calls)
	}
}
