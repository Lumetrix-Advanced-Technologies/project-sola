package closer

import "testing"

// SetHealthCapsForTest lowers the row caps of closer's cross-workspace health lists (channels: workspace × channel rows;
// meta_connect: workspaces) until the test ends, so a test reaches them with a few workspaces (BUG-1028).
func SetHealthCapsForTest(t testing.TB, channels, meta int) {
	t.Helper()
	prevChannels, prevMeta := channelHealthCap, metaHealthCap
	channelHealthCap, metaHealthCap = channels, meta
	t.Cleanup(func() { channelHealthCap, metaHealthCap = prevChannels, prevMeta })
}
