package livestream

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseOptionsRequiresExplicitViewerAccess(t *testing.T) {
	valid := func(id string) bool { return strings.HasPrefix(id, "viewer-") }
	for _, value := range []any{nil, "", "  ", "*", "viewer-1,all", "viewer-1,", "bad", []string{"viewer-1"}} {
		if _, err := ParseOptions("fixture", map[string]any{"allow_from": value}, valid); err == nil || !strings.Contains(err.Error(), "allow_from") {
			t.Errorf("allow_from = %#v: got %v, want validation error", value, err)
		}
	}
	if _, err := ParseOptions("fixture", nil, valid); err == nil {
		t.Fatal("omitting allow_from admitted an unspecified audience")
	}
	public, err := ParseOptions("fixture", map[string]any{"allow_from": " all "}, valid)
	if err != nil {
		t.Fatal(err)
	}
	if !public.AllowAll || len(public.Viewers) != 0 || public.Reconnect {
		t.Fatalf("public options = %+v", public)
	}
	if got, want := public.Queue, (Config{Capacity: 32, ViewerCooldown: 5 * time.Second, DuplicateWindow: 2 * time.Second}); !reflect.DeepEqual(got, want) {
		t.Fatalf("queue defaults = %+v, want %+v", got, want)
	}
}

func TestParseOptionsQueueSettings(t *testing.T) {
	valid := func(string) bool { return true }
	o, err := ParseOptions("fixture", map[string]any{
		"allow_from": "first, second, first", "blocked_terms": []any{"blocked"},
		"queue_capacity": int64(8), "viewer_cooldown": "250ms", "duplicate_window": "0s",
	}, valid)
	if err != nil {
		t.Fatal(err)
	}
	if o.AllowAll || !reflect.DeepEqual(o.Viewers, map[string]struct{}{"first": {}, "second": {}}) {
		t.Fatalf("viewer options = %+v", o)
	}
	if want := (Config{Capacity: 8, ViewerCooldown: 250 * time.Millisecond, BlockedTerms: []string{"blocked"}}); !reflect.DeepEqual(o.Queue, want) {
		t.Fatalf("queue = %+v, want %+v", o.Queue, want)
	}
	for key, values := range map[string][]any{
		"queue_capacity":   {0, -1, 2.5, "8"},
		"viewer_cooldown":  {"-1s", "soon", 1},
		"duplicate_window": {"-1s"},
		"blocked_terms":    {"blocked", []any{"blocked", 1}},
	} {
		for _, value := range values {
			if _, err := ParseOptions("fixture", map[string]any{"allow_from": "all", key: value}, valid); err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("%s = %#v: got %v, want validation error", key, value, err)
			}
		}
	}
}

func TestParsePublicStagePets(t *testing.T) {
	valid := func(string) bool { return true }
	options, err := ParseOptions("fixture", map[string]any{"allow_from": "all", "public_pets": "main, other, main"}, valid)
	if err != nil || !reflect.DeepEqual(options.PublicPets, []string{"main", "other"}) {
		t.Fatalf("public pets = %v, error = %v", options.PublicPets, err)
	}
	for _, value := range []any{"", "main,", "main,../other", "a b", 3} {
		if _, err := ParseOptions("fixture", map[string]any{"allow_from": "all", "public_pets": value}, valid); err == nil {
			t.Errorf("public_pets = %#v: expected validation error", value)
		}
	}
}
