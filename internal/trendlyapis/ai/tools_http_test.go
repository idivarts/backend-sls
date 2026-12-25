package ai

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/idivarts/backend-sls/internal/trendlyapis/ai/tools"
)

/*
 * The whole catalogue has to survive an MCP client's validator.
 *
 * It did not: 35 of the 43 tools take no required argument, ObjectSchema
 * stores the nil, and `"required": null` made the Agent SDK reject the
 * entire tools/list answer — so a local agent was told the trendly server's
 * tools "failed to load", the editor's twelve along with them.
 */
func TestPublishedSchemasAreValid(t *testing.T) {
	for _, tool := range tools.AllTools() {
		s := publishableSchema(tool.Function.Parameters)
		/*
		 * Checked through the JSON, not through `v == nil`.
		 *
		 * That is the check the first fix used, and it passed while the
		 * deployed catalogue still carried `"required": null` — because a
		 * typed nil slice in an `any` is not equal to nil. The only
		 * honest question is what the client actually receives.
		 */
		b, err := json.Marshal(s)
		if err != nil {
			t.Errorf("%s: will not marshal: %v", tool.Function.Name, err)
			continue
		}
		var back map[string]any
		if err := json.Unmarshal(b, &back); err != nil {
			t.Errorf("%s: will not round-trip: %v", tool.Function.Name, err)
			continue
		}
		for k, v := range back {
			if v == nil {
				t.Errorf("%s: %q arrives as null — %s", tool.Function.Name, k, b)
			}
		}
		if s["type"] != "object" {
			t.Errorf("%s: type is %v", tool.Function.Name, s["type"])
		}
		if _, ok := s["properties"]; !ok {
			t.Errorf("%s: no properties", tool.Function.Name)
		}
	}
}

func TestPublishableSchemaKeepsWhatIsThere(t *testing.T) {
	in := map[string]any{
		"type":       "object",
		"properties": map[string]any{"designId": map[string]any{"type": "string"}},
		"required":   []string{"designId"},
	}
	out := publishableSchema(in)
	req, ok := out["required"].([]string)
	if !ok || len(req) != 1 || req[0] != "designId" {
		t.Fatalf("a real required list was not kept: %#v", out["required"])
	}
}

func TestPublishableSchemaOfNil(t *testing.T) {
	out := publishableSchema(nil)
	if out["type"] != "object" {
		t.Errorf("type = %v", out["type"])
	}
	if _, ok := out["properties"]; !ok {
		t.Error("no properties")
	}
}

// The exact shape that got through the first time.
func TestPublishableSchemaDropsATypedNil(t *testing.T) {
	var none []string
	out := publishableSchema(map[string]any{
		"type": "object", "properties": map[string]any{}, "required": none,
	})
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), "null") {
		t.Fatalf("a typed nil survived: %s", b)
	}
}
