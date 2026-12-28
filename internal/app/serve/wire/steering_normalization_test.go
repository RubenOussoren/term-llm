package wire_test

import (
	"reflect"
	"testing"

	"github.com/term-llm/term-llm/internal/app/serve/wire"
)

func TestNormalizeSteeringObjectTraversesStructuredEventFields(t *testing.T) {
	input := map[string]any{
		"event": []any{"response.interjection", map[string]any{"type": "response.interjection", "pending_interjection": "obsolete"}},
		"action": map[string]any{
			"event": "interject",
			"label": "interject",
		},
		"content": map[string]any{"event": "interject", "pending_interjection": "user data"},
	}
	want := map[string]any{
		"event": []any{"response.interjection", map[string]any{"type": "response.steering"}},
		"action": map[string]any{
			"event": "steer",
			"label": "interject",
		},
		"content": map[string]any{"event": "interject", "pending_interjection": "user data"},
	}
	if got := wire.NormalizeSteeringObject(input, true); !reflect.DeepEqual(got, want) {
		t.Fatalf("canonical projection = %#v, want %#v", got, want)
	}
}

func TestNormalizeSteeringObjectLeavesSourceAvailableForAnotherProjection(t *testing.T) {
	input := []any{
		map[string]any{"steering_id": "first", "pending_steering_text": "queued"},
		map[string]any{"steering_id": "second", "active_rush": true},
	}

	canonical := wire.NormalizeSteeringObject(input, true).([]any)
	canonical[0].(map[string]any)["steering_id"] = "edited"
	canonical[1] = nil

	want := []any{
		map[string]any{"interjection_id": "first", "pending_interjection": "queued"},
		map[string]any{"interjection_id": "second"},
	}
	if got := wire.NormalizeSteeringObject(input, false); !reflect.DeepEqual(got, want) {
		t.Fatalf("legacy projection after editing canonical result = %#v, want %#v", got, want)
	}
	if got := input[1].(map[string]any)["active_rush"]; got != true {
		t.Fatalf("legacy projection changed source active_rush to %#v", got)
	}
}
