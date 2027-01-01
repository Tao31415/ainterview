//go:build baseline && loopback

package transport

import "testing"

// Inject latency immediately before the first PCM append while the
// conversation lock is held, leaving decoding and the real store intact.
func TestTransportBargeInDuringSlowAppend(t *testing.T) {
	for _, wire := range []string{"opus", "pcm"} {
		t.Run(wire, func(t *testing.T) {
			testBargeInStall(t, wire, "append", func(c *Conversation, block func()) {
				c.clientsMu.Lock()
				defer c.clientsMu.Unlock()
				if len(c.clients) != 1 {
					t.Fatalf("expected one controller, got %d connections", len(c.clients))
				}
				for _, v := range c.clients {
					c.mu.Lock()
					v.trace.stallAppend = block
					c.mu.Unlock()
				}
			})
		})
	}
}
