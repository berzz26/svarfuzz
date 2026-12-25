package ratelimit

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"math/big"
	"sync"
	"sync/atomic"
	"time"

	"github.com/berzz26/svarfuzz/internal/sarvam"
	"golang.org/x/time/rate"
)

var (
	// ErrBudgetExceeded is returned when --max-requests or --max-chars would be exceeded.
	ErrBudgetExceeded = errors.New("run budget exceeded")
	// ErrFatalAPIStatus is returned on 402 (out of credits), 403 (bad key), or 422 (model disabled).
	ErrFatalAPIStatus = errors.New("fatal API status")
)

const (
	DefaultRPS         = 1.0
	DefaultMaxRequests = int64(50)
	DefaultMaxChars    = int64(15000)
	DefaultBaseBackoff = 1 * time.Second
)

// Config configures token-bucket rate limiting and hard budget caps.
type Config struct {
	RPS         float64
	MaxRequests int64
	MaxChars    int64
	BaseBackoff time.Duration // optional override for testing
}

// Guard enforces global request/char budgets, token-bucket pacing, bounded retries,
// and immediate cancellation of all workers on fatal API statuses (402/403/422).
type Guard struct {
	limiter     *rate.Limiter
	maxRequests int64
	maxChars    int64
	baseBackoff time.Duration

	usedRequests atomic.Int64
	usedChars    atomic.Int64

	mu       sync.RWMutex
	fatalErr error
	cancel   context.CancelFunc
}

// NewGuard creates a Guard and a child cancellable context tied to fatal API aborts.
func NewGuard(parent context.Context, cfg Config) (*Guard, context.Context) {
	rps := cfg.RPS
	if rps <= 0 {
		rps = DefaultRPS
	}
	maxReq := cfg.MaxRequests
	if maxReq <= 0 {
		maxReq = DefaultMaxRequests
	}
	maxChars := cfg.MaxChars
	if maxChars <= 0 {
		maxChars = DefaultMaxChars
	}
	baseBackoff := cfg.BaseBackoff
	if baseBackoff <= 0 {
		baseBackoff = DefaultBaseBackoff
	}

	ctx, cancel := context.WithCancel(parent)
	return &Guard{
		limiter:     rate.NewLimiter(rate.Limit(rps), 1),
		maxRequests: maxReq,
		maxChars:    maxChars,
		baseBackoff: baseBackoff,
		cancel:      cancel,
	}, ctx
}

// Acquire checks fatal state, reserves request and character budget atomically,
// and waits for the token bucket before permitting a live API request.
func (g *Guard) Acquire(ctx context.Context, chars int) error {
	if err := g.FatalErr(); err != nil {
		return err
	}
	if chars < 0 {
		chars = 0
	}

	// Atomically reserve 1 request slot.
	for {
		cur := g.usedRequests.Load()
		if cur+1 > g.maxRequests {
			return fmt.Errorf("%w: max requests cap (%d) reached", ErrBudgetExceeded, g.maxRequests)
		}
		if g.usedRequests.CompareAndSwap(cur, cur+1) {
			break
		}
	}

	// Atomically reserve character budget; refund request slot if over cap.
	for {
		cur := g.usedChars.Load()
		if cur+int64(chars) > g.maxChars {
			g.usedRequests.Add(-1)
			return fmt.Errorf("%w: max chars cap (%d) reached (used=%d, next=%d)", ErrBudgetExceeded, g.maxChars, cur, chars)
		}
		if g.usedChars.CompareAndSwap(cur, cur+int64(chars)) {
			break
		}
	}

	if err := g.limiter.Wait(ctx); err != nil {
		// Refund unused reservations on cancellation.
		g.usedRequests.Add(-1)
		g.usedChars.Add(-int64(chars))
		if ferr := g.FatalErr(); ferr != nil {
			return ferr
		}
		return err
	}
	return nil
}

// RecordFatal stores the first fatal API error and cancels the guard context
// so no concurrent worker fires another billable request.
func (g *Guard) RecordFatal(status int, detail string) {
	g.mu.Lock()
	if g.fatalErr == nil {
		if detail != "" {
			g.fatalErr = fmt.Errorf("%w: HTTP %d (%s)", ErrFatalAPIStatus, status, detail)
		} else {
			g.fatalErr = fmt.Errorf("%w: HTTP %d", ErrFatalAPIStatus, status)
		}
		g.cancel()
	}
	g.mu.Unlock()
}

// FatalErr returns the fatal API error if one has been recorded, else nil.
func (g *Guard) FatalErr() error {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.fatalErr
}

// DoWithRetry executes fn with bounded retries on 429/503/504, honoring Retry-After
// when present, and immediately halting without retries on 402/403/422.
func (g *Guard) DoWithRetry(
	ctx context.Context,
	maxRetries int,
	fn func(context.Context) (httpStatus int, retryAfterSec int, err error),
) error {
	if maxRetries < 0 {
		maxRetries = 0
	}

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if ferr := g.FatalErr(); ferr != nil {
			return ferr
		}
		if err := ctx.Err(); err != nil {
			return err
		}

		status, retryAfterSec, err := fn(ctx)
		if sarvam.IsFatalStatus(status) {
			g.RecordFatal(status, "halting run immediately")
			return g.FatalErr()
		}
		if err == nil && !sarvam.IsRetryableStatus(status) {
			return nil
		}
		if !sarvam.IsRetryableStatus(status) {
			return err
		}
		if attempt == maxRetries {
			if err != nil {
				return fmt.Errorf("exhausted %d retries after HTTP %d: %w", maxRetries, status, err)
			}
			return fmt.Errorf("exhausted %d retries after HTTP %d", maxRetries, status)
		}

		wait := g.computeBackoff(attempt, retryAfterSec)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			if ferr := g.FatalErr(); ferr != nil {
				return ferr
			}
			return ctx.Err()
		case <-timer.C:
		}
	}
	return nil
}

// Stats returns total acquired request count and character count.
func (g *Guard) Stats() (requests int64, chars int64) {
	return g.usedRequests.Load(), g.usedChars.Load()
}

func (g *Guard) computeBackoff(attempt int, retryAfterSec int) time.Duration {
	if retryAfterSec > 0 {
		return time.Duration(retryAfterSec)*time.Second + jitterDuration(g.baseBackoff/4)
	}
	exp := float64(g.baseBackoff) * math.Pow(2, float64(attempt))
	d := time.Duration(exp)
	if d > 30*time.Second {
		d = 30 * time.Second
	}
	return d + jitterDuration(d/4)
}

func jitterDuration(max time.Duration) time.Duration {
	if max <= 0 {
		return 0
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		return 0
	}
	return time.Duration(n.Int64())
}
