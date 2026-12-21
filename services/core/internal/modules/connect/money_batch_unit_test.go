package connect

import (
	"slices"
	"testing"
)

// NEW-18 (D-1080): the console confirmation above an amount guards the assistant tools that move money. Of the MCP
// write tools only create_manual_order does (an order the buyer owes); the others change stock counts, listings or a
// conversation. A new write tool fails this test until someone decides whether it needs the confirmation
// (mcp_confirm.go) and adds it here (money review 2026-12-08).
func TestMCPWriteToolsReviewedForMoneyConfirmation(t *testing.T) {
	reviewed := map[string]bool{ // tool → moves money (and so goes through the confirmation)
		"create_manual_order":   true,
		"adjust_stock":          false,
		"reply_to_conversation": false,
		"publish_product":       false,
		"set_listing_paused":    false,
	}
	var writes []string
	for _, tl := range mcpTools {
		if tl.Write {
			writes = append(writes, tl.Name)
			if _, ok := reviewed[tl.Name]; !ok {
				t.Errorf("write tool %s was not reviewed for the money confirmation (NEW-18)", tl.Name)
			}
		}
	}
	for name := range reviewed {
		if !slices.Contains(writes, name) {
			t.Errorf("reviewed tool %s is no longer a write tool: update this list", name)
		}
	}
}
