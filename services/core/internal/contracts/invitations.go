// Owned by identity (the consumer) until the notifications module that provides it exists (P2-12: self-hosted email
// and SMS, founders 2026-12-07; A-27). Added 2026-12-07; additive.

package contracts

import (
	"context"

	"github.com/google/uuid"
)

// Invitations delivers sign-in invitations — a new account's one-time password, an operator's password reset — by
// email or SMS. identity resolves it lazily at call time: while no module provides it (today), or when it answers
// Sent=false, identity hands the one-time password back ONCE to the operator or owner who created the account
// (CLI, ops console, the invite response), who passes it on privately (A-27 option 1).
//
// tenantID is the workspace the person joins (uuid.Nil for platform operators). Implementations must never log the
// password and should send it only over the channel they report.
type Invitations interface {
	SendInvitation(ctx context.Context, tenantID uuid.UUID, in Invitation) (InvitationResult, error)
}

// Invitation kinds.
const (
	InvitationPlatformAdmin = "platform_admin" // a new platform operator (`owletly admin create`)
	InvitationWorkspaceUser = "workspace_user" // a new member or a tester workspace's owner
	InvitationPasswordReset = "password_reset" // an operator reset the password
)

// Invitation is one message to deliver.
type Invitation struct {
	Kind              string `json:"kind"`
	Email             string `json:"email"`
	Name              string `json:"name"`
	WorkspaceName     string `json:"workspace_name,omitempty"`
	TemporaryPassword string `json:"-"` // never serialised
}

// InvitationResult says whether the invitation left (and how).
type InvitationResult struct {
	Sent    bool   `json:"sent"`
	Channel string `json:"channel,omitempty"` // email | sms
}
