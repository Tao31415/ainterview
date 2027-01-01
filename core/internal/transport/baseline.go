//go:build baseline && !loopback

package transport

import (
	"fmt"
	"time"
)

// Only the isolated measurement binary emits these markers. Use a separate
// stream from WebSocket traffic and never log session or provider data.
func (baselineInput) mark(stage string, _ uint32) {
	if stage != "endpoint" && stage != "generated" {
		return
	}
	fmt.Printf("baseline %s %d\n", stage, time.Now().UnixMicro())
}
