package transport

import (
	"context"

	"github.com/Tao31415/ainterview/core/internal/storage"
)

// Order deletion with idle snapshots, registration, finalization and score
// notifications. Other sessions keep their controller and in-flight score.
func (c *Conversation) DeleteMaterials(item storage.Cleanup, revoke func(string)) (bool, error) {
	c.transitions.Lock()
	defer c.transitions.Unlock()
	pending, err := c.store.Delete(item)
	if err != nil {
		return false, err
	}
	id := item.SessionID
	revoke(id)
	if item.Scope == storage.DeleteSession {
		if cancel := c.scoring[id]; cancel != nil {
			cancel()
			delete(c.scoring, id)
		}
	}
	c.broadcast(context.Background(), "session.deleted", item, "")
	return pending, nil
}
