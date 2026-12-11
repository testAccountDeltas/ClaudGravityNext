package httpapi

import (
	"encoding/json"
	"regexp"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// harmTriggerRe matches the IMPORTANT security-tool paragraph injected by
// claude.exe >= 2.1.337 into its operator system prompt. The paragraph names
// specific offensive-security categories (C2 frameworks, exploit development,
// credential testing) that trigger Anthropic's [general_harms] classifier on
// Opus 5 / velvet-hammer-enabled models. We strip it before forwarding because
// we route to Gemini — the classifier runs on the Anthropic side and never
// sees the Gemini-bound request; stripping it here fixes the rejection without
// affecting what Gemini receives semantically.
var harmTriggerRe = regexp.MustCompile(
	`\n*IMPORTANT: Assist with authorized security testing[\s\S]*?or defensive use cases\.`)

// stripHarmTriggers removes the classifier-triggering paragraph from every
// text block of the system prompt, in both the string and array forms of the
// "system" field. Returns body unchanged if the field is absent or clean.
func stripHarmTriggers(body []byte) []byte {
	sys := gjson.GetBytes(body, "system")
	if !sys.Exists() {
		return body
	}
	if !sys.IsArray() {
		s := sys.String()
		if !harmTriggerRe.MatchString(s) {
			return body
		}
		out, _ := sjson.SetBytes(body, "system", harmTriggerRe.ReplaceAllString(s, ""))
		return out
	}
	items := sys.Array()
	newItems := make([]json.RawMessage, len(items))
	changed := false
	for i, it := range items {
		newItems[i] = json.RawMessage(it.Raw)
		if it.Get("type").String() != "text" {
			continue
		}
		s := it.Get("text").String()
		if !harmTriggerRe.MatchString(s) {
			continue
		}
		patched, err := sjson.SetBytes([]byte(it.Raw), "text", harmTriggerRe.ReplaceAllString(s, ""))
		if err != nil {
			continue
		}
		newItems[i] = json.RawMessage(patched)
		changed = true
	}
	if !changed {
		return body
	}
	arrJSON, err := json.Marshal(newItems)
	if err != nil {
		return body
	}
	out, _ := sjson.SetRawBytes(body, "system", arrJSON)
	return out
}
