package rendering

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

/*
 * A function that can reach this package must be told the queue's name.
 *
 * dispatch() reads VIDEO_RENDER_JOB_QUEUE and VIDEO_RENDER_JOB_DEFINITION out
 * of the environment, and serverless sets environment PER FUNCTION. So a
 * handler can import this package, hold the provider-wide batch:SubmitJob
 * grant, deploy green, and still have every render it starts fail with
 * errNoQueue — because nobody told that one function the names.
 *
 * It has happened three times:
 *
 *   trendly_studio_apis   every studio render answered 502 dispatch_failed
 *   studio_sqs            authored films sat on "queued" for a job nobody ran
 *   scheduled_publish_sqs every destination of a scheduled post failed with
 *                         "render queue is not configured for this stage"
 *
 * Each was found from the outside, by a user watching something not happen.
 * Nothing in the build, the deploy or the logs pointed at the cause, because
 * from the code's point of view nothing is wrong: an unset env var is a valid
 * empty string.
 *
 * The test is deliberately coarse. It asks "can this function reach the
 * rendering package at all", not "does it call Submit*" — a handler that
 * imports rendering only to resolve a film gets asked for two env vars it
 * will not read, which costs two lines of YAML. The other error costs a
 * user's scheduled post.
 */
func TestEveryFunctionThatDispatchesRendersKnowsTheQueue(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go toolchain on PATH")
	}
	root := repoRoot(t)

	raw, err := os.ReadFile(filepath.Join(root, "serverless.trendly.yml"))
	if err != nil {
		t.Fatalf("read serverless.trendly.yml: %v", err)
	}
	blocks := functionBlocks(string(raw))
	if len(blocks) < 10 {
		t.Fatalf("parsed only %d function blocks — the file's shape changed and this test is now blind", len(blocks))
	}

	const pkg = "github.com/idivarts/backend-sls/internal/trendlyapis/rendering"
	need := []string{"VIDEO_RENDER_JOB_QUEUE", "VIDEO_RENDER_JOB_DEFINITION"}

	type result struct {
		name    string
		missing []string
	}
	var (
		mu      sync.Mutex
		results []result
		wg      sync.WaitGroup
	)
	for name, blk := range blocks {
		dir := handlerDir(blk)
		if dir == "" {
			continue
		}
		wg.Add(1)
		go func(name, blk, dir string) {
			defer wg.Done()
			cmd := exec.Command("go", "list", "-deps", "./"+dir)
			cmd.Dir = root
			out, err := cmd.Output()
			if err != nil || !strings.Contains(string(out), pkg+"\n") {
				return
			}
			var missing []string
			for _, k := range need {
				if !strings.Contains(blk, k+":") {
					missing = append(missing, k)
				}
			}
			if len(missing) > 0 {
				mu.Lock()
				results = append(results, result{name, missing})
				mu.Unlock()
			}
		}(name, blk, dir)
	}
	wg.Wait()

	for _, r := range results {
		t.Errorf("function %q can reach the rendering package but its environment is missing %s.\n"+
			"Every render it starts will fail with %q and nothing will say why.\n"+
			"Add to its `environment:` block in serverless.trendly.yml:\n"+
			"      VIDEO_RENDER_JOB_QUEUE:\n        Ref: RenderJobQueue\n"+
			"      VIDEO_RENDER_JOB_DEFINITION:\n        Ref: RenderJobDefinition",
			r.name, strings.Join(r.missing, " and "), errNoQueue.Error())
	}
}

// functionBlocks returns the text of each entry under `functions:`, keyed by
// its name. Entries are two-space indented; their keys are deeper.
func functionBlocks(s string) map[string]string {
	lines := strings.Split(s, "\n")
	start := -1
	for i, l := range lines {
		if l == "functions:" {
			start = i + 1
			break
		}
	}
	if start < 0 {
		return nil
	}
	head := regexp.MustCompile(`^  ([A-Za-z0-9_]+):\s*$`)
	out := map[string]string{}
	name, body := "", []string{}
	flush := func() {
		if name != "" {
			out[name] = strings.Join(body, "\n")
		}
	}
	for _, l := range lines[start:] {
		if l != "" && !strings.HasPrefix(l, " ") {
			break // back to a top-level key: functions: is over
		}
		if m := head.FindStringSubmatch(l); m != nil {
			flush()
			name, body = m[1], nil
			continue
		}
		body = append(body, l)
	}
	flush()
	return out
}

var handlerRe = regexp.MustCompile(`handler:\s*(functions/[^\s]+)/main\.go`)

func handlerDir(block string) string {
	if m := handlerRe.FindStringSubmatch(block); m != nil {
		return m[1]
	}
	return ""
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatal("could not find the repo root")
	return ""
}
