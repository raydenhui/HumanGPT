package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/raydenhui/HumanGPT/internal/client"
	"github.com/raydenhui/HumanGPT/internal/config"
	"github.com/raydenhui/HumanGPT/internal/store"
)

func parsePruneDuration(raw string) (time.Duration, error) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "0" {
		return 0, nil
	}
	if strings.HasSuffix(s, "d") {
		num := strings.TrimSuffix(s, "d")
		days, err := strconv.ParseFloat(num, 64)
		if err != nil || days < 0 {
			return 0, fmt.Errorf("invalid duration %q", raw)
		}
		return time.Duration(days * float64(24*time.Hour)), nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("invalid duration %q", raw)
	}
	return d, nil
}

func normalizeTargetURL(target string) string {
	t := strings.TrimSpace(target)
	if t == "" {
		t = "http://127.0.0.1:8000"
	}
	if !strings.Contains(t, "://") {
		t = "http://" + t
	}
	return strings.TrimRight(t, "/")
}

func runDB(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "prune" {
		fmt.Fprintln(stderr, "Usage: humangpt db prune [--env-file .env] [--db path] [--older-than 7d] [--vacuum]")
		return 2
	}
	fs := flag.NewFlagSet("db prune", flag.ContinueOnError)
	fs.SetOutput(stderr)
	envFile := fs.String("env-file", ".env", "path to a .env file (missing is fine)")
	dbPath := fs.String("db", "", "SQLite file (default DB_PATH or the user data folder)")
	olderThanRaw := fs.String("older-than", "7d", "delete finished requests older than duration (e.g. 24h, 7d, 0 for all)")
	vacuum := fs.Bool("vacuum", false, "run SQLite VACUUM after pruning")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	olderThan, err := parsePruneDuration(*olderThanRaw)
	if err != nil {
		fmt.Fprintln(stderr, "humangpt db prune:", err)
		return 2
	}
	cfg, err := config.Load(*envFile, os.LookupEnv)
	if err != nil {
		fmt.Fprintln(stderr, "humangpt db prune:", err)
		return 1
	}
	path := cfg.DBPath
	if strings.TrimSpace(*dbPath) != "" {
		path = *dbPath
	}
	st, err := store.Open(path)
	if err != nil {
		fmt.Fprintln(stderr, "humangpt db prune:", err)
		return 1
	}
	defer st.Close()
	n, err := st.PruneRequests(olderThan, *vacuum)
	if err != nil {
		fmt.Fprintln(stderr, "humangpt db prune:", err)
		return 1
	}
	fmt.Fprintf(stdout, "Pruned %d finished requests from %s\n", n, path)
	return 0
}

func runQueue(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "Usage: humangpt queue <list|show> [flags]")
		return 2
	}
	switch args[0] {
	case "list":
		return runQueueList(args[1:], stdout, stderr)
	case "show":
		return runQueueShow(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "humangpt queue: unknown subcommand %q (expected list or show)\n", args[0])
		return 2
	}
}

func runQueueList(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("queue list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	target := fs.String("url", "http://127.0.0.1:8000", "server base URL")
	token := fs.String("token", os.Getenv("OPERATOR_TOKEN"), "operator token")
	done := fs.Bool("done", false, "list finished requests instead of pending")
	status := fs.String("status", "", "filter finished requests by exact state")
	endpoint := fs.String("endpoint", "", "filter by endpoint path")
	search := fs.String("q", "", "search text")
	limit := fs.Int("limit", 50, "maximum rows to return")
	asJSON := fs.Bool("json", false, "print JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	c := client.New(normalizeTargetURL(*target), *token, "cli")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	items, err := c.ListRequestsFiltered(ctx, client.ListOptions{
		Done:     *done,
		Search:   *search,
		Status:   *status,
		Endpoint: *endpoint,
		Limit:    *limit,
	})
	if err != nil {
		fmt.Fprintln(stderr, "humangpt queue list:", err)
		return 1
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{"requests": items})
		return 0
	}
	if len(items) == 0 {
		fmt.Fprintln(stdout, "No requests.")
		return 0
	}
	for _, it := range items {
		snip := strings.Join(strings.Fields(it.Snippet), " ")
		fmt.Fprintf(stdout, "%s  %-11s  %-20s  %-12s  %s\n", it.ID, it.State, it.Endpoint, it.Model, snip)
	}
	return 0
}

func runQueueShow(args []string, stdout, stderr io.Writer) int {
	var id string
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		id, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("queue show", flag.ContinueOnError)
	fs.SetOutput(stderr)
	target := fs.String("url", "http://127.0.0.1:8000", "server base URL")
	token := fs.String("token", os.Getenv("OPERATOR_TOKEN"), "operator token")
	asJSON := fs.Bool("json", false, "print JSON output")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if id == "" && fs.NArg() > 0 {
		id = fs.Arg(0)
	}
	if strings.TrimSpace(id) == "" {
		fmt.Fprintln(stderr, "Usage: humangpt queue show <id> [--url ...] [--token ...] [--json]")
		return 2
	}
	c := client.New(normalizeTargetURL(*target), *token, "cli")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	det, err := c.GetRequest(ctx, id)
	if err != nil {
		fmt.Fprintln(stderr, "humangpt queue show:", err)
		return 1
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(det)
		return 0
	}
	fmt.Fprintf(stdout, "ID: %s\nState: %s\nEndpoint: %s\nModel: %s\nStream: %v\n",
		det.Request.ID, det.Request.State, det.Request.Endpoint, det.Request.Model, det.Request.Stream)
	for _, msg := range det.Summary.Messages {
		fmt.Fprintf(stdout, "\n[%s]\n%s\n", msg.Role, msg.Text)
	}
	if len(det.Response) > 0 && string(det.Response) != "null" {
		fmt.Fprintf(stdout, "\n[response]\n%s\n", string(det.Response))
	}
	return 0
}

func runReply(args []string, stdout, stderr io.Writer) int {
	var id string
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		id, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("reply", flag.ContinueOnError)
	fs.SetOutput(stderr)
	target := fs.String("url", "http://127.0.0.1:8000", "server base URL")
	token := fs.String("token", os.Getenv("OPERATOR_TOKEN"), "operator token")
	operator := fs.String("operator", os.Getenv("HUMANGPT_OPERATOR"), "operator name")
	text := fs.String("text", "", "reply text")
	textFile := fs.String("text-file", "", "read reply text from file")
	reasoning := fs.String("reasoning", "", "optional reasoning/thinking text")
	toolName := fs.String("tool", "", "tool function name to call")
	toolArgs := fs.String("args", "{}", "JSON arguments for --tool")
	finishReason := fs.String("finish-reason", "", "finish reason override")
	refusal := fs.String("refusal", "", "refusal message")
	errStatus := fs.Int("error", 0, "inject HTTP error status (400-599)")
	errCode := fs.String("code", "", "error code for --error")
	errMsg := fs.String("message", "", "error message for --error")
	retryAfter := fs.Int("retry-after", 0, "Retry-After seconds for --error")
	discard := fs.Bool("discard", false, "discard the request (503)")
	forceTimeout := fs.Bool("timeout", false, "force timeout on the request (504)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if id == "" && fs.NArg() > 0 {
		id = fs.Arg(0)
	}
	if strings.TrimSpace(id) == "" {
		fmt.Fprintln(stderr, "Usage: humangpt reply <id> [flags]")
		return 2
	}
	modes := 0
	if *discard {
		modes++
	}
	if *forceTimeout {
		modes++
	}
	if *errStatus != 0 {
		modes++
	}
	if modes > 1 {
		fmt.Fprintln(stderr, "humangpt reply: --discard, --timeout, and --error are mutually exclusive")
		return 2
	}

	c := client.New(normalizeTargetURL(*target), *token, *operator)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	switch {
	case *discard:
		if err := c.Discard(ctx, id); err != nil {
			fmt.Fprintln(stderr, "humangpt reply:", err)
			return 1
		}
		fmt.Fprintf(stdout, "Discarded %s\n", id)
		return 0
	case *forceTimeout:
		if err := c.Timeout(ctx, id); err != nil {
			fmt.Fprintln(stderr, "humangpt reply:", err)
			return 1
		}
		fmt.Fprintf(stdout, "Timed out %s\n", id)
		return 0
	case *errStatus != 0:
		err := c.InjectError(ctx, id, client.ErrorInput{
			Status:      *errStatus,
			Code:        *errCode,
			Message:     *errMsg,
			RetryAfterS: *retryAfter,
		})
		if err != nil {
			fmt.Fprintln(stderr, "humangpt reply:", err)
			return 1
		}
		fmt.Fprintf(stdout, "Injected HTTP %d on %s\n", *errStatus, id)
		return 0
	}

	body := *text
	if strings.TrimSpace(*textFile) != "" {
		raw, err := os.ReadFile(*textFile)
		if err != nil {
			fmt.Fprintln(stderr, "humangpt reply:", err)
			return 1
		}
		body = string(raw)
	}
	in := client.AnswerInput{
		Text:         body,
		Reasoning:    *reasoning,
		Refusal:      *refusal,
		FinishReason: *finishReason,
	}
	if strings.TrimSpace(*toolName) != "" {
		if !json.Valid([]byte(*toolArgs)) {
			fmt.Fprintln(stderr, "humangpt reply: --args must be valid JSON")
			return 2
		}
		in.ToolCalls = []client.ToolCallInput{{
			Name:      strings.TrimSpace(*toolName),
			Arguments: json.RawMessage(strings.TrimSpace(*toolArgs)),
		}}
	}
	if err := c.Answer(ctx, id, in); err != nil {
		fmt.Fprintln(stderr, "humangpt reply:", err)
		return 1
	}
	fmt.Fprintf(stdout, "Answered %s\n", id)
	return 0
}
