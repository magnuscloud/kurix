package explore

import (
	"encoding/base64"
	"fmt"
	"strings"
)

// lastApplied is the annotation kubectl apply keeps; for a Secret it holds
// the whole manifest, values included.
const lastApplied = "kubectl.kubernetes.io/last-applied-configuration"

// IsSecret reports whether an object is a core Secret.
func IsSecret(rt ResourceType) bool { return rt.Group == "" && rt.Kind == "Secret" }

// Mask hides the values of a Secret in place: data and stringData entries
// become "<masked: N bytes>" (keys and sizes stay, so a missing key is still
// visible), and the last-applied-configuration annotation, which would carry
// the values, is dropped. Other objects are left alone.
func Mask(rt ResourceType, obj map[string]any) {
	if !IsSecret(rt) || obj == nil {
		return
	}
	if d, ok := obj["data"].(map[string]any); ok {
		for k, v := range d {
			n := 0
			if s, ok := v.(string); ok {
				if b, err := base64.StdEncoding.DecodeString(s); err == nil {
					n = len(b)
				} else {
					n = len(s)
				}
			}
			d[k] = fmt.Sprintf("<masked: %d bytes>", n)
		}
	}
	if d, ok := obj["stringData"].(map[string]any); ok {
		for k, v := range d {
			s, _ := v.(string)
			d[k] = fmt.Sprintf("<masked: %d bytes>", len(s))
		}
	}
	if md, ok := obj["metadata"].(map[string]any); ok {
		if an, ok := md["annotations"].(map[string]any); ok {
			delete(an, lastApplied)
			if len(an) == 0 {
				delete(md, "annotations")
			}
		}
	}
}

// containsFold reports whether s contains sub, ignoring case.
func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), sub)
}
