package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"text/tabwriter"
)

var version = "dev"

type headerFlags http.Header

func (h *headerFlags) String() string { return "" }

func (h *headerFlags) Set(raw string) error {
	name, value, ok := strings.Cut(raw, ":")
	if !ok {
		return fmt.Errorf("invalid header %q (expected Key: Value)", raw)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("invalid header %q (empty name)", raw)
	}
	if *h == nil {
		*h = make(headerFlags)
	}
	http.Header(*h).Add(name, strings.TrimSpace(value))
	return nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("probe", flag.ContinueOnError)
	fs.SetOutput(stderr)

	method := fs.String("method", http.MethodGet, "HTTP method")
	timeout := fs.Duration("timeout", defaultTimeout, "per-request timeout")
	concurrency := fs.Int("concurrency", defaultConcurrency, "number of concurrent workers")
	retries := fs.Int("retries", 0, "retry count for network errors, 429 and 5xx")
	retryWait := fs.Duration("retry-wait", defaultRetryWait, "wait duration between retries")
	expect := fs.Int("expect", 0, "expected HTTP status code (default: any 2xx or 3xx)")
	userAgent := fs.String("user-agent", "probe/"+version, "User-Agent header")
	var headers headerFlags
	fs.Var(&headers, "header", "custom HTTP header as 'Key: Value' (repeatable)")
	asJSON := fs.Bool("json", false, "print output as a JSON array")
	showVersion := fs.Bool("version", false, "print version")

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *showVersion {
		fmt.Fprintln(stdout, version)
		return 0
	}
	httpMethod := strings.ToUpper(strings.TrimSpace(*method))
	if httpMethod == "" {
		fmt.Fprintln(stderr, "probe: -method cannot be empty")
		return 2
	}
	if *timeout <= 0 {
		fmt.Fprintln(stderr, "probe: -timeout must be greater than 0")
		return 2
	}
	if *concurrency <= 0 {
		fmt.Fprintln(stderr, "probe: -concurrency must be greater than 0")
		return 2
	}
	if *retries < 0 {
		fmt.Fprintln(stderr, "probe: -retries cannot be negative")
		return 2
	}
	if *retryWait <= 0 {
		fmt.Fprintln(stderr, "probe: -retry-wait must be greater than 0")
		return 2
	}
	if *expect != 0 && (*expect < 100 || *expect > 599) {
		fmt.Fprintln(stderr, "probe: -expect must be between 100 and 599")
		return 2
	}

	urls, err := collectURLs(fs.Args(), stdin)
	if err != nil {
		fmt.Fprintf(stderr, "probe: %v\n", err)
		return 2
	}

	cfg := Config{
		Method:       httpMethod,
		Timeout:      *timeout,
		Concurrency:  *concurrency,
		Retries:      *retries,
		RetryWait:    *retryWait,
		ExpectStatus: *expect,
		UserAgent:    *userAgent,
		Headers:      http.Header(headers),
	}

	results := CheckAll(ctx, urls, cfg)
	if err := writeResults(stdout, results, *asJSON); err != nil {
		fmt.Fprintf(stderr, "probe: %v\n", err)
		return 2
	}

	for _, r := range results {
		if !r.OK {
			return 1
		}
	}
	return 0
}

func collectURLs(args []string, stdin io.Reader) ([]string, error) {
	var out []string
	if len(args) > 0 {
		out = make([]string, 0, len(args))
		for _, arg := range args {
			if s := strings.TrimSpace(arg); s != "" {
				out = append(out, s)
			}
		}
	} else {
		sc := bufio.NewScanner(stdin)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			out = append(out, line)
		}
		if err := sc.Err(); err != nil {
			return nil, err
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no URLs provided")
	}
	return out, nil
}

func writeResults(w io.Writer, results []Result, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(results)
	}

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, r := range results {
		state := "FAIL"
		if r.OK {
			state = "OK"
		}
		status := "-"
		if r.StatusCode > 0 {
			status = fmt.Sprintf("%d", r.StatusCode)
		}
		if r.Error != "" {
			fmt.Fprintf(tw, "%s\t%s\t%dms\t%s\t%s\n", state, status, r.LatencyMS, r.URL, r.Error)
		} else {
			fmt.Fprintf(tw, "%s\t%s\t%dms\t%s\n", state, status, r.LatencyMS, r.URL)
		}
	}
	return tw.Flush()
}
