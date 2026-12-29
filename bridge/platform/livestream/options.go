package livestream

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
)

// Options controls admission, queuing, and reconnects for a livestream room.
type Options struct {
	ProfileKind, ProfileID string
	ConnectionProblem      func(error) string

	Model      LocalModel
	Broadcast  Broadcast
	Queue      Config
	AllowAll   bool
	Viewers    map[string]struct{}
	Reconnect  bool
	PublicPets []string
}

// ParseOptions reads the settings shared by livestream platforms. The caller
// supplies a validator for its viewer IDs and selects whether to reconnect.
func ParseOptions(platform string, opts map[string]any, validViewer func(string) bool) (Options, error) {
	var o Options
	o.Model.Name, _ = opts["public_model"].(string)
	o.Model.URL, _ = opts["public_model_url"].(string)
	o.Model.Headers, _ = opts["public_model_headers"].(map[string]string)
	o.Model.Topic, _ = opts["public_topic"].(string)
	if raw, exists := opts["public_pets"]; exists {
		value, ok := raw.(string)
		if !ok {
			return Options{}, fmt.Errorf("%s: public_pets must be comma-separated pet IDs", platform)
		}
		for _, id := range strings.Split(value, ",") {
			id = strings.TrimSpace(id)
			if id == "" || id == "." || id == ".." || len(utf16.Encode([]rune(id))) > 64 ||
				strings.ContainsAny(id, "@/\\:") || strings.IndexFunc(id, func(r rune) bool {
				return unicode.IsSpace(r) || unicode.IsControl(r)
			}) >= 0 {
				return Options{}, fmt.Errorf("%s: public_pets must be comma-separated pet IDs without spaces", platform)
			}
			if !slices.Contains(o.PublicPets, id) {
				o.PublicPets = append(o.PublicPets, id)
			}
		}
	}
	switch port := opts["public_model_port"].(type) {
	case int:
		o.Model.Port = port
	case int64:
		if port > 0 && port <= 65535 {
			o.Model.Port = int(port)
		}
	}
	allowed, _ := opts["allow_from"].(string)
	allowed = strings.TrimSpace(allowed)
	if allowed == "" {
		return Options{}, fmt.Errorf("%s: set allow_from to trusted viewer IDs or \"all\" for public access", platform)
	}
	if allowed == "all" {
		o.AllowAll = true
	} else {
		o.Viewers = make(map[string]struct{})
		for _, id := range strings.Split(allowed, ",") {
			id = strings.TrimSpace(id)
			if id == "" || id == "all" || !validViewer(id) {
				return Options{}, fmt.Errorf("%s: allow_from must be comma-separated viewer IDs or \"all\"", platform)
			}
			o.Viewers[id] = struct{}{}
		}
	}

	var err error
	o.Queue, err = ParseQueueOptions(platform, opts)
	if err != nil {
		return Options{}, err
	}
	return o, nil
}

// ParseQueueOptions supplies the same defaults to the dashboard and the listener.
func ParseQueueOptions(platform string, opts map[string]any) (Config, error) {
	q := Config{Capacity: 32, ViewerCooldown: 5 * time.Second, DuplicateWindow: 2 * time.Second}
	for kind, key := range [...]string{"chat", "paid", "gift"} {
		if raw, ok := opts[key+"_priority"]; ok {
			priority, _ := raw.(string)
			if priority != "low" && priority != "normal" && priority != "high" {
				return Config{}, fmt.Errorf("%s: invalid %s_priority", platform, key)
			}
			q.Priority[kind] = priority
		}
		if raw, ok := opts[key+"_disabled"]; ok {
			disabled, ok := raw.(bool)
			if !ok {
				return Config{}, fmt.Errorf("%s: %s_disabled must be boolean", platform, key)
			}
			q.Disabled[kind] = disabled
		}
	}
	switch terms := opts["blocked_terms"].(type) {
	case []any:
		for _, term := range terms {
			value, ok := term.(string)
			if !ok {
				return Config{}, fmt.Errorf("%s: blocked_terms must contain strings", platform)
			}
			q.BlockedTerms = append(q.BlockedTerms, value)
		}
	case []string:
		q.BlockedTerms = append([]string(nil), terms...)
	case nil:
	default:
		return Config{}, fmt.Errorf("%s: blocked_terms must be a string list", platform)
	}

	if value, exists := opts["queue_capacity"]; exists {
		var capacity int
		switch number := value.(type) {
		case int:
			capacity = number
		case int64:
			capacity = int(number)
			if int64(capacity) != number {
				capacity = 0
			}
		}
		if capacity <= 0 {
			return Config{}, fmt.Errorf("%s: queue_capacity must be a positive integer", platform)
		}
		q.Capacity = capacity
	}
	for _, window := range []struct {
		key   string
		value *time.Duration
	}{
		{"viewer_cooldown", &q.ViewerCooldown},
		{"paid_cooldown", &q.PaidCooldown},
		{"gift_cooldown", &q.GiftCooldown},
		{"duplicate_window", &q.DuplicateWindow},
	} {
		if value, exists := opts[window.key]; exists {
			raw, _ := value.(string)
			d, err := time.ParseDuration(strings.TrimSpace(raw))
			if err != nil || d < 0 {
				return Config{}, fmt.Errorf("%s: %s must be a nonnegative duration string", platform, window.key)
			}
			*window.value = d
		}
	}
	return q, nil
}
