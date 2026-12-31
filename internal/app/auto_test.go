package app

import (
	"testing"

	"github.com/Intersubjective/tentura-assistant/internal/catalog"
)

func TestOnlyPersonalPrivateActionsSkipApproval(t *testing.T) {
	for _, c := range []struct {
		name, kind string
		want       bool
	}{
		{"tentura_field_pin", "private", true},
		{"tentura_field_pin", "outward", false},
		{"tentura_discussion_post", "private", false},
		{"tentura_profile_update", "private", false},
		{"tentura_request_publish", "outward", false},
	} {
		if personal(&catalog.Tool{Name: c.name, Kind: c.kind}) != c.want {
			t.Error(c.name, c.kind)
		}
	}
}
