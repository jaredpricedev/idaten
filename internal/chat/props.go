// Message properties: which ones a caller may set, and how large they may be.
package chat

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"muster/internal/core"
)

// maxProps bounds what one message carries beside its text. Properties are indexed and sent to every member.
const maxProps = 128 << 10

// callerProps keeps only what the API lets a caller set. The server and the interface act on the other keys, so a
// person could forge a system notice, a run card or an already-expired burn timer with them.
func callerProps(u *core.User, in map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range in {
		switch {
		case strings.HasPrefix(k, "x-"):
			out[k] = v
		case k == "attachments" && u.Kind == "bot":
			if a := cleanAttachments(v); len(a) > 0 {
				out[k] = a
			}
		}
	}
	return out
}

var colorRE = regexp.MustCompile(`^(#[0-9a-fA-F]{3,8}|good|warning|danger)$`)

// cleanAttachments drops links that are not web addresses and colours that are not colours.
func cleanAttachments(v any) []any {
	list, _ := v.([]any)
	out := []any{}
	for _, e := range list {
		a, ok := e.(map[string]any)
		if !ok {
			continue
		}
		for k, v := range a {
			s, isText := v.(string)
			link := strings.HasSuffix(k, "_link") || strings.HasSuffix(k, "_url") || strings.HasSuffix(k, "_icon") || strings.HasSuffix(k, "Url")
			if link && !(isText && (strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://"))) || k == "color" && !(isText && colorRE.MatchString(s)) {
				delete(a, k)
			}
		}
		out = append(out, a)
	}
	return slices.Clip(out)
}

func checkProps(p map[string]any) error {
	if b, err := json.Marshal(p); err != nil || len(b) > maxProps {
		return core.Invalid("props", "The attachments and properties of one message can be at most 128 KB. Send less, or attach a file.")
	}
	return nil
}
