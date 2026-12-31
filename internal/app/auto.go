package app

import (
	"strings"

	"github.com/Intersubjective/tentura-assistant/internal/catalog"
)

// Changes that only the user sees and can undo run without an approval button.
// Everything else, including anything the server marks outward, still asks.
// The server can ask for its own confirmation, which is always shown.
var personalActions = map[string]bool{
	"attention_ack": true, "attention_mark_request_seen": true, "attention_mark_seen": true,
	"attention_mark_unread": true, "attention_mark_unseen": true,
	"context_add": true, "fact_save": true, "feedback_prompt_later": true,
	"field_acknowledge_new": true, "field_favourite_restore": true, "field_hide": true,
	"field_pin": true, "field_snapshot_save": true, "field_tag_magnet_upsert": true,
	"field_unhide": true, "field_unpin": true, "forward_mark_read": true,
	"noisy_wall_set": true, "notification_preferences_set": true,
	"person_tag_create": true, "person_tag_members_apply": true, "person_tag_restore": true,
	"person_tag_update": true, "tags_apply": true, "phantom_hide": true, "phantom_unhide": true,
	"post_draft": true, "post_mute": true, "post_pin": true, "post_unmute": true, "post_unpin": true,
	"request_archive": true, "request_draft": true, "request_unarchive": true,
	"request_update_seen": true,
}

func personal(tool *catalog.Tool) bool {
	return tool != nil && tool.Kind == "private" && personalActions[strings.TrimPrefix(tool.Name, "tentura_")]
}
