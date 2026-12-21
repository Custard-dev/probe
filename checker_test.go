package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCheckAllStatusesAndOrder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slow":
			time.Sleep(80 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
		case "/ok":
			w.WriteHeader(http.StatusOK)
		case "/redirect":
			w.Header().Set("Location", "/ok")
			w.WriteHeader(http.StatusFound)
		case "/notfound":
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	urls := []string{
		srv.URL + "/slow",
		srv.URL + "/ok",
		srv.URL + "/redirect",
		srv.URL + "/notfound",
		srv.URL + "/err",
	}

	results := CheckAll(context.Background(), urls, Config{
		Concurrency: 3,
		Timeout:     2 * time.Second,
		Client:      client,
	})

	if len(results) != len(urls) {
		t.Fatalf("got %d results, want %d", len(results), len(urls))
	}

	wantOK := []bool{true, true, true, false, false}
	wantCode := []int{200, 200, 302, 404, 500}
	for i, r := range results {
		if r.URL != urls[i] {
			t.Errorf("result[%d].URL = %q, want %q", i, r.URL, urls[i])
		}
		if r.OK != wantOK[i] {
			t.Errorf("result[%d].OK = %v, want %v (err=%q)", i, r.OK, wantOK[i], r.Error)
		}
		if r.StatusCode != wantCode[i] {
			t.Errorf("result[%d].StatusCode = %d, want %d", i, r.StatusCode, wantCode[i])
		}
	}
}

func TestCheckAllExpectStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/204" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	results := CheckAll(context.Background(), []string{
		srv.URL + "/204",
		srv.URL + "/200",
	}, Config{
		ExpectStatus: http.StatusNoContent,
		Timeout:      2 * time.Second,
	})

	if !results[0].OK {
		t.Errorf("expected 204 to pass, got error %q", results[0].Error)
	}
	if results[1].OK {
		t.Errorf("expected 200 to fail when expecting 204")
	}
}

func TestCheckAllRetrySucceeds(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) < 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	results := CheckAll(context.Background(), []string{srv.URL}, Config{
		Retries:   2,
		RetryWait: 10 * time.Millisecond,
		Timeout:   2 * time.Second,
	})

	r := results[0]
	if !r.OK {
		t.Fatalf("expected OK after retry, got error %q", r.Error)
	}
	if r.Attempts != 2 {
		t.Errorf("Attempts = %d, want 2", r.Attempts)
	}
}

func TestCheckAllNoRetryOn404(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	results := CheckAll(context.Background(), []string{srv.URL}, Config{
		Retries:   3,
		RetryWait: 5 * time.Millisecond,
		Timeout:   2 * time.Second,
	})

	if results[0].OK {
		t.Fatal("expected 404 to fail")
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("hits = %d, want 1", got)
	}
}

func TestCheckAllTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	results := CheckAll(context.Background(), []string{srv.URL}, Config{
		Timeout: 30 * time.Millisecond,
	})

	if results[0].OK {
		t.Fatal("expected timeout failure")
	}
	if results[0].Error == "" {
		t.Fatal("expected non-empty error on timeout")
	}
}

func TestCheckAllContextCanceledDuringRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	results := CheckAll(ctx, []string{srv.URL}, Config{
		Retries:   5,
		RetryWait: 2 * time.Second,
		Timeout:   2 * time.Second,
	})

	if results[0].OK {
		t.Fatal("expected failure on canceled context")
	}
	if !strings.Contains(results[0].Error, "canceled") {
		t.Errorf("error = %q, want context canceled", results[0].Error)
	}
}

func TestCheckAllInvalidURLs(t *testing.T) {
	results := CheckAll(context.Background(), []string{
		"ftp://example.com",
		"http://",
		"not-a-url",
	}, Config{Timeout: time.Second})

	for i, r := range results {
		if r.OK {
			t.Errorf("result[%d] (%q) unexpectedly OK", i, r.URL)
		}
		if r.Error == "" {
			t.Errorf("result[%d] (%q) missing error", i, r.URL)
		}
	}
}

func TestCheckAllHeaders(t *testing.T) {
	var gotAuth, gotUA string
	var gotTags []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotUA = r.Header.Get("User-Agent")
		gotTags = r.Header.Values("X-Tag")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	headers := http.Header{}
	headers.Add("Authorization", "Bearer token")
	headers.Add("X-Tag", "a")
	headers.Add("X-Tag", "b")
	headers.Set("User-Agent", "custom-agent/1.0")

	results := CheckAll(context.Background(), []string{srv.URL}, Config{
		Timeout:   2 * time.Second,
		UserAgent: "probe/dev",
		Headers:   headers,
	})

	if !results[0].OK {
		t.Fatalf("expected OK, got %q", results[0].Error)
	}
	if gotAuth != "Bearer token" {
		t.Errorf("Authorization = %q, want %q", gotAuth, "Bearer token")
	}
	if gotUA != "custom-agent/1.0" {
		t.Errorf("User-Agent = %q, want %q", gotUA, "custom-agent/1.0")
	}
	if len(gotTags) != 2 || gotTags[0] != "a" || gotTags[1] != "b" {
		t.Errorf("X-Tag = %v, want [a b]", gotTags)
	}
}

func TestRunCLI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ok" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	t.Run("version", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := run(context.Background(), []string{"-version"}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("code = %d, want 0", code)
		}
		if strings.TrimSpace(out.String()) != version {
			t.Errorf("output = %q, want %q", out.String(), version)
		}
	})

	t.Run("stdin json all ok", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		in := strings.NewReader("# comment line\n\n" + srv.URL + "/ok\n")
		code := run(context.Background(), []string{"-json", "-method", "head"}, in, &out, &errBuf)
		if code != 0 {
			t.Fatalf("code = %d, want 0 (stderr=%q)", code, errBuf.String())
		}
		var results []Result
		if err := json.Unmarshal(out.Bytes(), &results); err != nil {
			t.Fatalf("invalid json: %v\n%s", err, out.String())
		}
		if len(results) != 1 || !results[0].OK || results[0].Method != http.MethodHead {
			t.Fatalf("unexpected results: %+v", results)
		}
	})

	t.Run("failure exit code 1", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := run(context.Background(), []string{srv.URL + "/ok", srv.URL + "/missing"}, nil, &out, &errBuf)
		if code != 1 {
			t.Fatalf("code = %d, want 1", code)
		}
		if !strings.Contains(out.String(), "OK") || !strings.Contains(out.String(), "FAIL") {
			t.Errorf("unexpected output: %q", out.String())
		}
	})

	t.Run("no urls exit code 2", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := run(context.Background(), nil, strings.NewReader("\n# only comments\n"), &out, &errBuf)
		if code != 2 {
			t.Fatalf("code = %d, want 2", code)
		}
	})

	t.Run("custom headers", func(t *testing.T) {
		var gotHeader string
		hsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotHeader = r.Header.Get("X-Env")
			w.WriteHeader(http.StatusOK)
		}))
		defer hsrv.Close()

		var out, errBuf bytes.Buffer
		code := run(context.Background(), []string{"-header", "X-Env: staging", hsrv.URL}, nil, &out, &errBuf)
		if code != 0 {
			t.Fatalf("code = %d, want 0 (stderr=%q)", code, errBuf.String())
		}
		if gotHeader != "staging" {
			t.Errorf("X-Env = %q, want %q", gotHeader, "staging")
		}
	})

	t.Run("invalid flags exit code 2", func(t *testing.T) {
		cases := [][]string{
			{"-method", " ", srv.URL + "/ok"},
			{"-header", "missing-colon", srv.URL + "/ok"},
			{"-header", ": value", srv.URL + "/ok"},
			{"-timeout", "0s", srv.URL + "/ok"},
			{"-concurrency", "0", srv.URL + "/ok"},
			{"-retries", "-1", srv.URL + "/ok"},
			{"-retry-wait", "0s", srv.URL + "/ok"},
			{"-expect", "99", srv.URL + "/ok"},
		}
		for _, args := range cases {
			var out, errBuf bytes.Buffer
			if code := run(context.Background(), args, nil, &out, &errBuf); code != 2 {
				t.Errorf("args %v: code = %d, want 2", args, code)
			}
		}
	})
}
