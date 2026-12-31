package agent

import (
	"context"
	"fmt"

	"github.com/google/jsonschema-go/jsonschema"
)

const maxPhotos = 10

type photoCountKey struct{}

// WithPhotos enables an append_photos proposal for count application-held photos
// in this Ask context. Only counts 1 through 10 enable it; other counts disable
// it, including when overriding a parent context. It carries no photo data and
// grants no write authority. The parent context must not be nil.
func WithPhotos(ctx context.Context, count int) context.Context {
	if count < 1 || count > maxPhotos {
		count = 0
	}
	return context.WithValue(ctx, photoCountKey{}, count)
}

type photoArgs struct {
	RequestID string `json:"request_id"`
	Cover     int    `json:"cover"`
}

const photoPrompt = `
The application has %d photos available for this turn, held outside the model. You cannot see these photos: do not claim vision, inspect them, describe their contents, or infer which photo would be best.
For an explicit user request to attach these photos to an existing Request, you may offer append_photos(request_id,cover). This is also how a photo becomes the cover: when the user asks to make the only photo the cover, use cover 1. Resolve the target Request with the supplied read tools if needed; never invent its ID. If the target or the user's cover selection is ambiguous, ask for clarification instead of proposing. Cover is 0 to keep the current cover (the default), or a 1-based index into these new photos, only when explicitly selected by the user. Ask the user for a numbered selection if needed; never choose a cover by guessing photo contents. Supply only request_id and cover, never photo URLs, file IDs, or bytes. This is only a pending proposal: it does not upload, attach, or write anything. The application owns the photos, authorization, approval, and execution. Do not claim photos were attached or a cover changed.`

// withPhotoTools creates a per-Ask view without changing the shared Agent or its
// tools' backing array. Both the wire schema and local gate use the same bound.
func (a *Agent) withPhotoTools(ctx context.Context) (*Agent, string, error) {
	count, _ := ctx.Value(photoCountKey{}).(int)
	if count < 1 || count > maxPhotos {
		return a, systemPrompt, nil
	}
	minimum, maximum := float64(0), float64(count)
	schema := &jsonschema.Schema{
		Type: "object",
		Properties: map[string]*jsonschema.Schema{
			"request_id": {Type: "string", MinLength: intPtr(1), MaxLength: intPtr(128), Pattern: `\S`},
			"cover":      {Type: "integer", Minimum: &minimum, Maximum: &maximum},
		},
		Required:             []string{"request_id", "cover"},
		AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		return nil, "", errConfig
	}
	scoped := *a
	scoped.tools = make([]toolSpec, len(a.tools)+1)
	copy(scoped.tools, a.tools)
	scoped.tools[len(a.tools)] = toolSpec{
		name:        "append_photos",
		description: "Propose attaching the available photos to an existing Request, with 0 to keep its cover or a user-selected 1-based new photo index. Requires application approval; never writes.",
		action:      appendPhotos, schema: schema, resolved: resolved,
	}
	return &scoped, systemPrompt + fmt.Sprintf(photoPrompt, count), nil
}
