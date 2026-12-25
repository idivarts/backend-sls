package ai

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/idivarts/backend-sls/internal/middlewares"
	"github.com/idivarts/backend-sls/internal/trendlyapis/ai/tools"
)

/*
 * The fetch tools, over HTTP.
 *
 * The registry has been reachable from one place only: the model loop in
 * this package, over the websocket. That is fine for the Trendly agent and
 * useless to everyone else — in particular the desktop's LOCAL agent, which
 * runs on the user's own Claude, holds no Trendly credentials of its own
 * and had no way to ask the brand a question. It was handed a block of text
 * at the start of the conversation and that was the whole of what it could
 * ever know.
 *
 * These two routes make the same registry callable: one to see what exists,
 * one to run it. The desktop proxies them behind an MCP server so the local
 * agent calls them as ordinary tools (Phase 3).
 *
 * ── The only thing standing between a brand and a stranger ──────────────
 * verifyBrandAccess, on every call, on the brandId IN THE PATH. The
 * registry's handlers all take brandID as an argument and trust it — they
 * are written to be called from a loop that has already checked. So the
 * check has to be here, before Dispatch, and it has to be the path's brand
 * rather than anything in the body.
 */

// HTTPListTools answers with every tool the registry holds: name, description
// and JSON schema, as the model is given them. Enough for a client to build
// an MCP server, or for a person to see what the assistant can reach.
func HTTPListTools(c *gin.Context) {
	managerID, _ := middlewares.GetUserId(c)
	brandID := c.Param("brandId")
	if brandID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "brandId is required"})
		return
	}
	if !verifyBrandAccess(brandID, managerID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "not a member of this brand"})
		return
	}

	all := tools.AllTools()
	out := make([]gin.H, 0, len(all))
	for _, t := range all {
		out = append(out, gin.H{
			"name":        t.Function.Name,
			"description": t.Function.Description,
			"schema":      publishableSchema(t.Function.Parameters),
		})
	}
	c.JSON(http.StatusOK, gin.H{"brandId": brandID, "count": len(out), "tools": out})
}

// maxToolArgs caps the argument body. The arguments are a handful of ids and
// numbers; anything larger is a mistake or an attempt to make the parser work.
const maxToolArgs = 64 << 10

// HTTPRunTool runs one registered tool against the brand in the path.
func HTTPRunTool(c *gin.Context) {
	managerID, _ := middlewares.GetUserId(c)
	brandID := c.Param("brandId")
	name := c.Param("name")
	if brandID == "" || name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "brandId and a tool name are required"})
		return
	}
	if !verifyBrandAccess(brandID, managerID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "not a member of this brand"})
		return
	}
	if !tools.Has(name) {
		c.JSON(http.StatusNotFound, gin.H{"error": "no such tool: " + name})
		return
	}

	/*
	 * The body is the tool's arguments, as an object — the same shape the
	 * model sends. Read as raw bytes rather than bound to a struct because
	 * Dispatch takes the JSON text and unmarshals it itself, and re-encoding
	 * a decoded map would lose number precision on an id that looks numeric.
	 */
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxToolArgs+1))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "could not read the arguments"})
		return
	}
	if len(raw) > maxToolArgs {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "the arguments are too large"})
		return
	}
	args := strings.TrimSpace(string(raw))
	if args != "" {
		// An OBJECT, not merely valid JSON: Dispatch unmarshals into a
		// map, so a list or a bare string fails inside the tool and comes
		// back as "the tool could not answer" — which sends a caller
		// looking at the brand's data for a fault in its own request.
		var probe map[string]any
		if err := json.Unmarshal([]byte(args), &probe); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "the arguments must be a JSON object"})
			return
		}
	}

	result, err := tools.Dispatch(c.Request.Context(), brandID, name, args)
	if err != nil {
		if errors.Is(err, tools.ErrToolNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "no such tool: " + name})
			return
		}
		/*
		 * 200 with an error field, not 5xx.
		 *
		 * The caller is an agent mid-turn. A tool that cannot answer —
		 * "there is no such design", "this brand has no strategy" — is an
		 * ANSWER, and one the model can act on; a 500 is a transport
		 * failure it will retry or give up on. Only the checks above, which
		 * are about the request rather than the data, get a status code.
		 */
		c.JSON(http.StatusOK, gin.H{"tool": name, "ok": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"tool": name, "ok": true, "result": json.RawMessage(result)})
}

/*
 * `"required": null` is not a JSON Schema.
 *
 * openrouter.ObjectSchema stores whatever `required` it was handed, and 35
 * of the 43 tools take no required argument and pass nil. OpenRouter has
 * never minded. An MCP client does: the Agent SDK validates a tools/list
 * answer, one null `required` fails the WHOLE response, and the agent is
 * told the server's tools could not be loaded — in the desktop that means
 * the EDITOR's twelve as well, because they ride the same list. Which is
 * exactly what the first run of this showed.
 *
 * Fixed here rather than in ObjectSchema so the bytes we send the model are
 * untouched. A key that cannot be expressed is dropped, not guessed: an
 * absent `required` already means "nothing is required".
 */
/*
 * `v == nil` is not enough, and the first attempt at this shipped without
 * noticing.
 *
 * ObjectSchema's `required` is a []string. When the caller passes nil it is
 * stored as an `any` holding a TYPED nil slice — which is not equal to nil,
 * so the plain check waved it through and the deploy changed nothing. The
 * only way to see it from here is reflection.
 */
func isNil(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Map, reflect.Ptr, reflect.Interface, reflect.Func, reflect.Chan:
		return rv.IsNil()
	}
	return false
}

func publishableSchema(in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{"type": "object", "properties": map[string]any{}}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		if isNil(v) {
			continue
		}
		out[k] = v
	}
	if _, ok := out["type"]; !ok {
		out["type"] = "object"
	}
	if _, ok := out["properties"]; !ok {
		out["properties"] = map[string]any{}
	}
	return out
}
