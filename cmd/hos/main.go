package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/yinger650/HarnessOS/contracts"
	"github.com/yinger650/HarnessOS/internal/client"
)

const usage = `hos --version | validate FILE | apply -f FILE [--revision N]
hos ui [--json] | doctor | list | inspect ID | page ID | logs ID [--tail 50]
hos start|stop|restart ID [--no-wait] [--timeout 15s] | run ID --key LOGICAL_KEY
hos operation OP | events [--after SEQ] | remove ID | metrics ID [--window 1h]
hos boost ID --rss-mib N --minutes N
Writes accept --request-key KEY. Pin stop/restart retries with --expected-run-id RUN. Output is JSON except for ui and events.`

var validID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

func main() { os.Exit(run(os.Args[1:])) }
func emit(data any) int {
	if json.NewEncoder(os.Stdout).Encode(data) != nil {
		return 5
	}
	return 0
}
func fail(err error) int {
	fmt.Fprintln(os.Stderr, err)
	var e *client.Error
	if errors.As(err, &e) {
		switch e.Status {
		case 401, 403:
			return 3
		case 409, 412:
			return 4
		case 400, 422:
			return 2
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return 6
	}
	return 5
}
func invalid() int { fmt.Fprintln(os.Stderr, usage); return 2 }
func parse(path string) (contracts.Manifest, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("UNREADABLE")
	}
	defer file.Close()
	return contracts.ParseManifest(file)
}
func run(args []string) int {
	if len(args) == 0 {
		return invalid()
	}
	verb := args[0]
	if verb == "--version" && len(args) == 1 {
		fmt.Println("hos 0.1.0-dev")
		return 0
	}
	if verb == "help" || verb == "--help" {
		fmt.Println(usage)
		return 0
	}
	if verb == "validate" && len(args) == 2 {
		_, err := parse(args[1])
		r := contracts.Validation{Valid: err == nil, Warnings: []string{"OFFLINE_ONLY"}, FieldErrors: []string{}}
		if err != nil {
			r.FieldErrors = append(r.FieldErrors, err.Error())
			emit(r)
			return 2
		}
		return emit(r)
	}
	opts := map[string]string{}
	var positional []string
	for i := 1; i < len(args); i++ {
		flag := args[i]
		switch flag {
		case "--no-wait", "--json":
			opts[flag] = "true"
		case "-f", "--revision", "--expected-run-id", "--request-key", "--minutes", "--rss-mib", "--tail", "--window", "--key", "--timeout", "--after":
			if i+1 >= len(args) || args[i+1] == "" {
				return invalid()
			}
			i++
			opts[flag] = args[i]
		default:
			if strings.HasPrefix(flag, "-") {
				return invalid()
			}
			positional = append(positional, flag)
		}
	}
	if opts["--expected-run-id"] != "" && verb != "stop" && verb != "restart" {
		return invalid()
	}
	home, err := client.Home()
	if err != nil {
		return fail(err)
	}
	c := client.New(home)
	timeout := 15 * time.Second
	if v := opts["--timeout"]; v != "" {
		timeout, err = time.ParseDuration(v)
		if err != nil || timeout <= 0 {
			return invalid()
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	key := opts["--request-key"]
	if key == "" {
		var buf [16]byte
		rand.Read(buf[:])
		key = fmt.Sprintf("%x", buf)
	}
	var id string
	if len(positional) == 1 {
		id = positional[0]
	} else if len(positional) > 1 {
		return invalid()
	}
	method, path := "GET", ""
	var body []byte
	var rev int64
	if opts["--revision"] != "" {
		rev, err = strconv.ParseInt(opts["--revision"], 10, 64)
		if err != nil || rev < 1 {
			return invalid()
		}
	}
	action := false
	switch verb {
	case "events":
		if err = c.Events(context.Background(), os.Stdout, opts["--after"]); err != nil {
			return fail(err)
		}
		return 0
	case "ui":
		path = "/ui"
	case "doctor":
		path = "/system"
	case "list":
		if id != "" {
			return invalid()
		}
		items := []json.RawMessage{}
		cursor := ""
		for {
			data, e := c.Call(ctx, "GET", "/services?cursor="+cursor, nil, "", 0)
			if e != nil {
				return fail(e)
			}
			var page struct {
				Items      []json.RawMessage
				NextCursor string
			}
			if json.Unmarshal(data, &page) != nil {
				return fail(errors.New("invalid directory response"))
			}
			items = append(items, page.Items...)
			if page.NextCursor == "" {
				break
			}
			if !validID.MatchString(page.NextCursor) || page.NextCursor <= cursor {
				return fail(errors.New("invalid cursor"))
			}
			cursor = page.NextCursor
		}
		return emit(map[string]any{"items": items})
	case "operation":
		if !regexp.MustCompile(`^[a-zA-Z0-9_-]{1,100}$`).MatchString(id) {
			return invalid()
		}
		path = "/operations/" + id
	case "apply":
		if opts["-f"] == "" || id != "" {
			return invalid()
		}
		m, e := parse(opts["-f"])
		if e != nil {
			fmt.Fprintln(os.Stderr, e)
			return 2
		}
		body, _ = json.Marshal(m)
		var v struct{ ID string }
		json.Unmarshal(body, &v)
		path = "/services/" + v.ID
		method = "PUT"
	default:
		if !validID.MatchString(id) {
			return invalid()
		}
		path = "/services/" + id
		switch verb {
		case "inspect":
		case "page":
			path += "/one-page"
		case "logs":
			n := 50
			if opts["--tail"] != "" {
				n, err = strconv.Atoi(opts["--tail"])
			}
			if err != nil || n < 1 || n > 500 {
				return invalid()
			}
			path += "/logs?tail=" + strconv.Itoa(n)
		case "metrics":
			window := opts["--window"]
			if window == "" {
				window = "1h"
			}
			if _, err = time.ParseDuration(window); err != nil {
				return invalid()
			}
			path += "/metrics?window=" + window
		case "start", "stop", "restart", "run", "boost", "remove":
			if verb == "remove" && rev > 0 {
				method = "DELETE"
				break
			}
			var view contracts.ServiceView
			data, e := c.Call(ctx, "GET", path, nil, "", 0)
			if e != nil {
				return fail(e)
			}
			if err = json.Unmarshal(data, &view); err != nil {
				return fail(err)
			}
			if rev == 0 {
				rev = view.Revision
			}
			switch verb {
			case "remove":
				method = "DELETE"
			case "boost":
				rss, e := strconv.ParseInt(opts["--rss-mib"], 10, 64)
				minutes, e2 := strconv.ParseInt(opts["--minutes"], 10, 64)
				if e != nil || e2 != nil || rss < 1 || minutes < 1 || minutes > 1440 {
					return invalid()
				}
				path += "/override"
				method = "PUT"
				body, _ = json.Marshal(contracts.Override{RssMiB: rss, TtlSeconds: 60 * minutes})
			default:
				a := contracts.Action{Action: verb}
				if verb == "stop" || verb == "restart" {
					a.ExpectedRunId = view.RunID
					if expected := opts["--expected-run-id"]; expected != "" {
						a.ExpectedRunId = &expected
					}
				}
				if verb == "run" {
					k := opts["--key"]
					if k == "" {
						return invalid()
					}
					a.LogicalKey = &k
				}
				method = "POST"
				path += "/actions"
				body, _ = json.Marshal(a)
				action = true
			}
		default:
			return invalid()
		}
	}
	data, err := c.Call(ctx, method, path, body, key, rev)
	if err != nil {
		if ctx.Err() != nil {
			return fail(ctx.Err())
		}
		return fail(err)
	}
	if action && opts["--no-wait"] == "" {
		var accepted contracts.Accepted
		if json.Unmarshal(data, &accepted) != nil || accepted.OperationID == "" {
			return fail(errors.New("missing operation"))
		}
		for {
			data, err = c.Call(ctx, "GET", "/operations/"+accepted.OperationID, nil, "", 0)
			if ctx.Err() != nil {
				emit(accepted)
				return fail(ctx.Err())
			}
			if err != nil {
				return fail(err)
			}
			var op contracts.Operation
			if err = json.Unmarshal(data, &op); err != nil {
				return fail(err)
			}
			if op.State == "failed" {
				emit(op)
				return 5
			}
			if op.State == "succeeded" {
				return emit(op)
			}
			select {
			case <-ctx.Done():
				emit(accepted)
				return fail(ctx.Err())
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	if verb == "ui" && opts["--json"] == "" {
		var v struct{ URL string }
		if json.Unmarshal(data, &v) != nil || v.URL == "" {
			return fail(errors.New("missing link"))
		}
		fmt.Println(v.URL)
		return 0
	}
	if len(data) == 0 {
		return 0
	}
	if _, err = io.WriteString(os.Stdout, strings.TrimSpace(string(data))+"\n"); err != nil {
		return 5
	}
	return 0
}
