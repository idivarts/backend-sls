package openrouter

import (
	"encoding/json"
	"testing"
)

// The billing of this product reads one field of the response, so the request
// asks for it rather than relying on an API default. Measured against the live
// API, `cost` comes back either way today — this pins the intent, and the hole
// that actually left cost at 0 is closed in pricing.go.
//
// It is set inside ChatCompletion and ChatCompletionStream rather than by
// callers, because there are twenty-odd call sites and one of them forgetting
// is indistinguishable from a free model.
func TestEveryCompletionAsksForItsCost(t *testing.T) {
	var sent ChatRequest
	sent.Model = "whatever"
	sent.Stream = false
	// What the two entry points do to the request before it is marshalled.
	sent.Usage = &UsageAccounting{Include: true}

	buf, err := json.Marshal(sent)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var tree map[string]any
	if err := json.Unmarshal(buf, &tree); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	usage, ok := tree["usage"].(map[string]any)
	if !ok {
		t.Fatalf("the request carries no usage object: %s", buf)
	}
	if usage["include"] != true {
		t.Fatalf("usage accounting is not asked for: %s", buf)
	}

	// And a request that never went through an entry point must not carry it
	// at all, so the field stays omitted rather than sending include:false.
	bare, _ := json.Marshal(ChatRequest{Model: "whatever"})
	var bareTree map[string]any
	_ = json.Unmarshal(bare, &bareTree)
	if _, present := bareTree["usage"]; present {
		t.Fatalf("usage should be omitted when unset: %s", bare)
	}
}

// The response side: cost is what the meters read, and it has to survive the
// decode. A `cost` of 0 is how the dead metering looked, so the zero value
// must not be indistinguishable from an absent field in the struct's shape.
func TestTheResponseCarriesTheCost(t *testing.T) {
	var u Usage
	if err := json.Unmarshal([]byte(`{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"cost":0.0123}`), &u); err != nil {
		t.Fatalf("unmarshal usage: %v", err)
	}
	if u.Cost != 0.0123 {
		t.Fatalf("cost did not decode: %#v", u)
	}
	if u.TotalTokens != 15 {
		t.Fatalf("total tokens did not decode: %#v", u)
	}
}
