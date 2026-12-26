package module

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
)

func TestActionCallTenantScoped(t *testing.T) {
	if _, _, err := (ActionCall{}).TenantScoped(context.Background()); !apperr.HasCode(err, "tenant_required") {
		t.Fatalf("no tenant: %v", err)
	}
	tid := uuid.New()
	ctx, got, err := (ActionCall{TenantID: &tid, Actor: audit.System("ops")}).TenantScoped(context.Background())
	if err != nil || got != tid || audit.ActorFrom(ctx).String() != audit.System("ops").String() {
		t.Fatalf("scoped: %v %v %v", got, audit.ActorFrom(ctx), err)
	}
}

func TestObjectSchema(t *testing.T) {
	props := map[string]any{"a": map[string]any{"type": "string"}}
	s := ObjectSchema(nil, props)
	if s["type"] != "object" || s["additionalProperties"] != false || s["required"] != nil {
		t.Fatalf("no required: %v", s)
	}
	if r := ObjectSchema([]any{"a"}, props)["required"].([]any); len(r) != 1 || r[0] != "a" {
		t.Fatalf("required: %v", r)
	}
}
