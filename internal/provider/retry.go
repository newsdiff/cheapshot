package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"time"
)

type RetryConfig struct {
	MaxAttempts    int
	BaseDelay      time.Duration
	MaxDelay       time.Duration
	Jitter         time.Duration
	RateLimitDelay time.Duration
}

func DefaultRetryConfig() RetryConfig {
	return RetryConfig{
		MaxAttempts:    3,
		BaseDelay:      1 * time.Second,
		MaxDelay:       30 * time.Second,
		Jitter:         500 * time.Millisecond,
		RateLimitDelay: 5 * time.Second,
	}
}

func IsRetryable(statusCode int) bool {
	return statusCode == http.StatusTooManyRequests || statusCode >= 500
}

func (rc RetryConfig) Backoff(attempt, statusCode int) time.Duration {
	base := rc.BaseDelay
	if statusCode == http.StatusTooManyRequests || statusCode == 529 {
		base = rc.RateLimitDelay
	}
	exp := time.Duration(float64(base) * math.Pow(2, float64(attempt)))
	if exp > rc.MaxDelay {
		exp = rc.MaxDelay
	}
	if rc.Jitter > 0 {
		exp += time.Duration(rand.Int64N(int64(rc.Jitter)))
	}
	return exp
}

// DoWithRetry returns no response of 400 or above: it is an *HTTPError.
func DoWithRetry(ctx context.Context, rc RetryConfig, fn func() (*http.Response, error)) (*http.Response, error) {
	var lastErr error
	for attempt := range rc.MaxAttempts {
		resp, err := fn()
		if err == nil && resp.StatusCode < 400 {
			return resp, nil
		}

		// It may be answered all the same, and paid for: a second one would be a second answer.
		if sent := (*url.Error)(nil); errors.As(err, &sent) && sent.Op == "Post" && sent.Timeout() {
			return nil, err
		}

		statusCode := 0
		lastErr = err
		if err == nil {
			statusCode = resp.StatusCode
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			lastErr = &HTTPError{StatusCode: statusCode, Body: body}
			if !IsRetryable(statusCode) {
				return nil, lastErr
			}
		}

		if attempt == rc.MaxAttempts-1 {
			break
		}

		delay := rc.Backoff(attempt, statusCode)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
	return nil, lastErr
}

type HTTPError struct {
	StatusCode int
	Body       []byte
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.StatusCode, e.Body)
}
