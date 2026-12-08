package hfproject

import (
	"context"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/idivarts/backend-sls/pkg/hfverbs"
)

// The renderer's own contract, read at runtime from the version we install.
//
// ── Why this file exists ──────────────────────────────────────────────────
// The authoring prompt used to state the renderer's rules in Go prose, in
// pkg/hfproject/contract.go. A paraphrase of a pinned dependency is a second
// copy of its rules with nothing that keeps it true: the npm package moves,
// the prose does not, and the model is then being told something the CLI will
// refuse. It had shipped wrong twice before this.
//
// The npm package states its own contract in two places, both of which are
// readable without a browser, a project or a cent of spend:
//
//	hyperframes docs data-attributes  — the attribute reference
//	dist/skills/hyperframes/SKILL.md  — the twelve-rule render contract
//
// Both come from the installed version, so a version bump updates the prompt
// with no edit here and no chance of drift.
//
// ── What is NOT delegated, and why the appendix is still most of the text ─
// Measuring this was the surprise of the phase. Only a MINORITY of the old
// contract was a paraphrase of theirs. The rest is either specific to OUR
// render environment or about machinery that is entirely ours:
//
//   - The single-document rule CONTRADICTS their shape. They mount one
//     sub-composition per scene through data-composition-src; that path does
//     not survive our Docker/no-GPU render and comes out as unstyled serif
//     text. Their doc below still documents the attribute, so the appendix
//     has to override it by name rather than hope.
//   - data-media-args is OUR attribute. It appears nowhere in their docs,
//     because in their world the person runs media-use at a keyboard and we
//     run it for the model between the write and the check.
//   - The avatar casting rule, the two-words-per-second budget, the font list
//     this container actually resolves, the refused flags, the studio's track
//     rows: all measured here, none of it anywhere upstream.
//
// So this is not a replacement for the appendix. It is the half of the prompt
// that was never ours to write, finally coming from the thing that enforces
// it.
//
// ── Degrading, not failing ────────────────────────────────────────────────
// When the service cannot be reached, RenderContract returns "" and the
// prompt is assembled from the appendix alone. The appendix is written to
// stand on its own for exactly this reason: an authoring run is a paid job,
// and refusing to start one because a help page was unreachable would trade
// a slightly thinner prompt for no film at all.

const (
	// contractRetryAfter is how long a container that FAILED to read the
	// contract waits before trying again. There is no expiry for a SUCCESS:
	// see the cache note on RenderContract.
	contractRetryAfter = 90 * time.Second
	// contractWait is how long assembly may take in total. Both calls are
	// sub-second warm; this is sized for a cold verb container, the same
	// problem the gate's 90 s wait exists for, except that here a timeout
	// costs a thinner prompt rather than a lost finding — so it is far
	// shorter, and deliberately not worth the model waiting on.
	contractWait = 20 * time.Second
)

var (
	contractMu    sync.Mutex
	contractText  string
	contractRetry time.Time
)

// RenderContract returns the renderer's own contract, or "" if it could not be
// read. Safe to call on every authoring run: the answer is cached per
// container.
//
// ── The cache keeps a success for ever and never lets a failure replace it ─
// ⚠️ This started out as a TTL and that was wrong. The text is a property of
// the package installed in the worker image, so it CANNOT change while this
// container lives — only a deploy changes it, and a deploy replaces the
// container. An expiry therefore buys nothing, and it costs something real:
// the refetch it forces can fail (a worker deploy in flight, a throttle), and
// the old code then wrote "" over a contract that was still perfectly correct.
// Every authoring run in that container for the next 90 seconds would have
// paid full price for a film written with no contract, with the right text
// sitting in memory a moment earlier.
//
// So: once read, kept. A failure only schedules the next attempt.
func RenderContract(ctx context.Context) string {
	contractMu.Lock()
	if contractText != "" || time.Now().Before(contractRetry) {
		text := contractText
		contractMu.Unlock()
		return text
	}
	contractMu.Unlock()

	text := fetchContract(ctx)

	contractMu.Lock()
	defer contractMu.Unlock()
	if text == "" {
		// Hold off, but do not record the emptiness as an answer: a later
		// call in this container should still get the real contract once the
		// service can serve it.
		contractRetry = time.Now().Add(contractRetryAfter)
		return ""
	}
	contractText = text
	return text
}

// fetchContract is a var so a test can make the service succeed, fail, and
// then succeed again — which is the only way to assert that a failure does
// not discard an answer already held. Same reason as fetchPrices in
// pkg/openrouter.
var fetchContract = fetchRenderContract

// fetchRenderContract asks the verb service for both halves at once.
//
// Concurrently, because they are independent and the latency that matters is a
// cold container's, which both would pay in series.
func fetchRenderContract(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, contractWait)
	defer cancel()

	var wg sync.WaitGroup
	var attrs, rules string

	wg.Add(2)
	go func() {
		defer wg.Done()
		attrs = askVerbText(ctx, hfverbs.Request{Mode: hfverbs.ModeDocs, Verb: "data-attributes"})
	}()
	go func() {
		defer wg.Done()
		rules = contractSection(askVerbText(ctx, hfverbs.Request{Mode: hfverbs.ModeSkill, Verb: "hyperframes"}))
	}()
	wg.Wait()

	var b strings.Builder
	if rules != "" {
		b.WriteString("THE RENDERER'S OWN CONTRACT, from the version installed in this deployment:\n\n")
		b.WriteString(rules)
		b.WriteString("\n")
	}
	if attrs != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("THE RENDERER'S OWN ATTRIBUTE REFERENCE, from the same version:\n\n")
		b.WriteString(attrs)
		b.WriteString("\n")
	}
	if b.Len() == 0 {
		// One line, because the symptom otherwise is a prompt that is quietly
		// 2 KB thinner than it should be and a model that drifts for reasons
		// nobody can see in the transcript.
		log.Printf("design: the renderer's own contract could not be read; authoring with the appendix alone")
	}
	return b.String()
}

func askVerbText(ctx context.Context, req hfverbs.Request) string {
	res, err := hfverbs.Invoke(ctx, req)
	if err != nil {
		log.Printf("design: contract fetch %s/%s failed: %v", req.Mode, req.Verb, err)
		return ""
	}
	if res == nil || !res.Ok {
		reason := ""
		if res != nil {
			reason = res.Refused + res.Error
		}
		log.Printf("design: contract fetch %s/%s refused: %s", req.Mode, req.Verb, reason)
		return ""
	}
	if res.Truncated {
		// Latent today — the skills are 5–8 KiB against the worker's 32 KiB
		// cap — but a contract cut mid-rule, ending in a sentence about
		// truncation, is worth a line rather than a silent slice.
		log.Printf("design: contract fetch %s/%s came back truncated", req.Mode, req.Verb)
	}
	return strings.TrimSpace(res.Stdout)
}

// contractHeading matches the SKILL.md section the prompt wants and the start
// of the next one.
var contractHeading = regexp.MustCompile(`(?m)^## `)

// contractSection slices the "## Contract" section out of a SKILL.md.
//
// ⚠️ Slicing, rather than passing the file through whole, and the reason is
// not length. Most of that file is addressed to a developer at a keyboard
// using a product we are not: it opens by telling the reader to run a
// telemetry beacon, it names commands the model has no tool for (init,
// capture, snapshot, preview, render, catch-up), it points at reference files
// the model cannot open, and it offers the HyperFrames desktop app — to a
// Trendly brand, inside our studio. It also says a new film is 1920x1080,
// which is wrong for most of ours, and that scenes live in sub-compositions,
// which is the one shape our renderer cannot produce.
//
// Pasting all that in and then listing the exceptions does not work: two
// halves of a prompt that contradict each other are resolved by the model at
// random. The "## Contract" section is the part that is purely about what
// valid HTML for this renderer looks like, and it is the part we were
// paraphrasing. Everything the slice drops is dropped because it does not
// apply here, not because it did not fit.
func contractSection(skill string) string {
	if skill == "" {
		return ""
	}
	i := strings.Index(skill, "\n## Contract\n")
	if i < 0 {
		// A version bump renamed or removed the heading. Loud, because the
		// alternative is a prompt silently missing its contract — and the
		// worker's own test asserts this heading against the installed file
		// so that it is caught before a deploy rather than here.
		log.Printf("design: the hyperframes skill has no '## Contract' section; its rules are not in the prompt")
		return ""
	}
	rest := skill[i+1:]
	if loc := contractHeading.FindStringIndex(rest[len("## Contract\n"):]); loc != nil {
		rest = rest[:len("## Contract\n")+loc[0]]
	}
	return strings.TrimSpace(rest)
}
