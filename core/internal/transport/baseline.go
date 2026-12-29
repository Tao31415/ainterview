//go:build baseline

package transport

import (
	"fmt"
	"time"
)

// Only the isolated measurement binary emits these markers. Use a separate
// stream from WebSocket traffic and never log session or provider data.
func markBaseline(stage string) {
	fmt.Printf("baseline %s %d\n", stage, time.Now().UnixMicro())
}
