package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"
)

const (
	defaultMethod      = http.MethodGet
	defaultTimeout     = 5 * time.Second
	defaultConcurrency = 5
	defaultRetryWait   = 250 * time.Millisecond
)

type Config struct {
	Method       string
	Timeout      time.Duration
	Concurrency  int
	Retries      int
	RetryWait    time.Duration
	ExpectStatus int
	UserAgent    string
	Headers      http.Header
	Client       *http.Client
}

type Result struct {
	URL        string `json:"url"`
	Method     string `json:"method"`
	StatusCode int    `json:"status_code,omitempty"`
	LatencyMS  int64  `json:"latency_ms"`
	Attempts   int    `json:"attempts"`
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
}

func (c Config) withDefaults() Config {
	if c.Method == "" {
		c.Method = defaultMethod
	}
	if c.Timeout <= 0 {
		c.Timeout = defaultTimeout
	}
	if c.Concurrency <= 0 {
		c.Concurrency = defaultConcurrency
	}
	if c.Retries < 0 {
		c.Retries = 0
	}
	if c.RetryWait <= 0 {
		c.RetryWait = defaultRetryWait
	}
	if c.Client == nil {
		c.Client = &http.Client{}
	}
	return c
}

type job struct {
	index int
	url   string
}

// CheckAll checks urls concurrently using a bounded worker pool and returns
// results in the same order as urls.
func CheckAll(ctx context.Context, urls []string, cfg Config) []Result {
	cfg = cfg.withDefaults()
	results := make([]Result, len(urls))
	if len(urls) == 0 {
		return results
	}

	workers := cfg.Concurrency
	if workers > len(urls) {
		workers = len(urls)
	}

	jobs := make(chan job, len(urls))
	for i, target := range urls {
		jobs <- job{index: i, url: target}
	}
	close(jobs)

	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for j := range jobs {
				results[j.index] = checkOne(ctx, j.url, cfg)
			}
		}()
	}
	wg.Wait()
	return results
}

func validateTarget(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("unsupported scheme %q (expected http or https)", u.Scheme)
	}
	if u.Host == "" {
		return errors.New("missing host")
	}
	return nil
}

func checkOne(ctx context.Context, target string, cfg Config) Result {
	res := Result{
		URL:    target,
		Method: cfg.Method,
	}

	if err := validateTarget(target); err != nil {
		res.Error = err.Error()
		return res
	}

	maxAttempts := cfg.Retries + 1
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if ctx.Err() != nil {
			res.Attempts = attempt - 1
			res.Error = ctx.Err().Error()
			return res
		}

		res.Attempts = attempt
		status, latency, err := doRequest(ctx, target, cfg)
		res.StatusCode = status
		res.LatencyMS = latency.Milliseconds()

		var retryable bool
		if err == nil {
			if isOK(status, cfg.ExpectStatus) {
				res.OK = true
				res.Error = ""
				return res
			}
			res.Error = fmt.Sprintf("unexpected status %d", status)
			retryable = isRetryableStatus(status)
		} else {
			res.Error = err.Error()
			retryable = ctx.Err() == nil
		}

		if attempt < maxAttempts && retryable {
			if !waitRetry(ctx, cfg.RetryWait) {
				res.Error = ctx.Err().Error()
				return res
			}
			continue
		}
		return res
	}

	return res
}

func doRequest(ctx context.Context, target string, cfg Config) (int, time.Duration, error) {
	reqCtx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, cfg.Method, target, nil)
	if err != nil {
		return 0, 0, err
	}
	if cfg.Headers != nil {
		req.Header = cfg.Headers.Clone()
	}
	if cfg.UserAgent != "" && req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", cfg.UserAgent)
	}

	start := time.Now()
	resp, err := cfg.Client.Do(req)
	latency := time.Since(start)
	if err != nil {
		return 0, latency, err
	}
	defer resp.Body.Close()

	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, latency, nil
}

func isOK(status, expect int) bool {
	if expect > 0 {
		return status == expect
	}
	return status >= 200 && status < 400
}

func isRetryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500
}

func waitRetry(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
