package module

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
)

// PermissionKeys returns every permission declared by every module (sorted,
// unique). identity and the JWT fallback build the RBAC map from it.
func (r *Registry) PermissionKeys() []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range r.order {
		for _, p := range m.Manifest().Permissions {
			if !seen[p.Key] {
				seen[p.Key] = true
				out = append(out, p.Key)
			}
		}
	}
	sort.Strings(out)
	return out
}

var (
	schemaMu    sync.Mutex
	schemaCache = map[string]*jsonschemax.Schema{}
)

func actionSchema(key string, raw map[string]any) (*jsonschemax.Schema, error) {
	schemaMu.Lock()
	defer schemaMu.Unlock()
	if s, ok := schemaCache[key]; ok {
		return s, nil
	}
	s, err := jsonschemax.Compile("actions/"+key, raw)
	if err != nil {
		return nil, err
	}
	schemaCache[key] = s
	return s, nil
}

// Invoke runs a manifest action the way the ops console must (contract §11):
//
//  1. the action must exist and its module must implement ActionRunner (404 / 422 action_not_runnable);
//  2. Scope "tenant" requires call.TenantID, "global" forbids it (400);
//  3. Input is validated against InputSchema (400 validation_failed with field errors);
//  4. Dangerous actions require call.Confirm == true (422 confirmation_required);
//  5. the call is audited ("<action key>" with Before=input, After=result or error) and run.
//
// al may be nil (no audit; tests only).
func (r *Registry) Invoke(ctx context.Context, call ActionCall, al *audit.Logger) (any, error) {
	m, spec, ok := r.Action(call.Key)
	if !ok {
		return nil, apperr.NotFound("action", call.Key)
	}
	runner, ok := m.(ActionRunner)
	if !ok {
		return nil, apperr.Unprocessable("action_not_runnable", fmt.Sprintf("module %s does not implement actions", m.Manifest().ID))
	}
	switch spec.Scope {
	case ScopeTenant:
		if call.TenantID == nil {
			return nil, apperr.Invalid("tenant required", apperr.Field("tenant_id", "required", "this action is tenant-scoped"))
		}
	case ScopeGlobal:
		if call.TenantID != nil {
			return nil, apperr.Invalid("global action", apperr.Field("tenant_id", "not_allowed", "this action is global"))
		}
	}
	if len(call.Input) == 0 || string(call.Input) == "null" {
		call.Input = json.RawMessage(`{}`)
	}
	if spec.InputSchema != nil {
		sch, err := actionSchema(spec.Key, spec.InputSchema)
		if err != nil {
			return nil, apperr.Internal(fmt.Errorf("action %s: bad input schema: %w", spec.Key, err))
		}
		if err := sch.ValidateJSON(call.Input); err != nil {
			return nil, err
		}
	}
	if spec.Dangerous && !call.Confirm {
		return nil, apperr.Unprocessable("confirmation_required", fmt.Sprintf("action %s is dangerous; resend with confirm=true", spec.Key))
	}
	if call.Actor.Type == "" {
		call.Actor = audit.ActorFrom(ctx)
	}
	res, runErr := runner.RunAction(audit.WithActor(ctx, call.Actor), call)
	if al != nil {
		input := RedactShownOnce(json.RawMessage(call.Input))
		after := map[string]any{"ok": runErr == nil}
		if runErr != nil {
			after["error"] = apperr.From(runErr).Message
		} else if res != nil {
			after["result"] = RedactShownOnce(res)
		}
		if err := al.RecordStandalone(ctx, audit.Entry{TenantID: call.TenantID, Actor: call.Actor, Action: spec.Key,
			Resource: "action", ResourceID: spec.Key, Before: input, After: after}); err != nil {
			return res, fmt.Errorf("action %s ran but audit failed: %w", spec.Key, err)
		}
	}
	return res, runErr
}

// shownOnceKeys are fields of action inputs and results that carry a secret shown once (identity's one-time
// passwords, recovery codes, API-key secrets, tokens): never written to the audit log.
var shownOnceKeys = map[string]bool{"temporary_password": true, "password": true, "secret": true, "access_token": true,
	"recovery_codes": true, "mfa_token": true}

// RedactShownOnce returns v as JSON-shaped data with every shown-once field replaced by "[redacted]" (2026-12-07: the
// audit of Registry.Invoke wrote the raw result, so a caller passing an audit logger — the CLI — would have stored
// identity.create_platform_admin's one-time password; ops audits with its own redaction and passed nil).
func RedactShownOnce(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var x any
	if json.Unmarshal(b, &x) != nil {
		return nil
	}
	var walk func(any) any
	walk = func(v any) any {
		switch t := v.(type) {
		case map[string]any:
			for k, val := range t {
				if shownOnceKeys[k] {
					t[k] = "[redacted]"
				} else {
					t[k] = walk(val)
				}
			}
		case []any:
			for i := range t {
				t[i] = walk(t[i])
			}
		}
		return v
	}
	return walk(x)
}
