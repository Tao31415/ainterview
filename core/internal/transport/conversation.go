package transport

import (
	"context"
	"sync"

	"github.com/Tao31415/ainterview/core/internal/session"
	"github.com/Tao31415/ainterview/core/internal/storage"
)

// Conversation coordinates the single active session across connections and
// provider reloads. Transitions and commits share one lock, so an old result
// cannot pass a check, get suspended, then write to a different session.
type Conversation struct {
	mu        sync.Mutex
	sess      *session.Session
	store     *storage.Store
	lifetime  context.Context
	cancel    context.CancelFunc
	lastInput <-chan struct{}
	stopReply context.CancelFunc
}

// NewConversation binds the restored model context to its persistent store.
func NewConversation(sess *session.Session, store *storage.Store) *Conversation {
	c := &Conversation{sess: sess, store: store}
	c.lifetime, c.cancel = context.WithCancel(context.Background())
	return c
}

func (c *Conversation) reset() {
	c.cancel()
	c.lifetime, c.cancel = context.WithCancel(context.Background())
	c.sess.Reset()
	c.lastInput = nil
	c.stopReply = nil
}

func (c *Conversation) start() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if id := c.store.SessionID(); id != "" {
		return id, nil
	}
	id, err := c.store.StartSession()
	if err == nil {
		c.reset()
	}
	return id, err
}

func (c *Conversation) end(id string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if id == "" || id != c.store.SessionID() {
		return false, nil
	}
	if err := c.store.EndSession(); err != nil {
		return false, err
	}
	c.reset()
	return true, nil
}

// commit persists before changing the context sent to the next model call.
// Only a user message can start a reply, and its context is frozen here.
func (c *Conversation) commit(ctx context.Context, id, role, text string) (session.Context, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return session.Context{}, err
	}
	if id == "" || id != c.store.SessionID() {
		return session.Context{}, context.Canceled
	}
	if err := c.store.SaveMessage(role, text); err != nil {
		return session.Context{}, err
	}
	c.sess.AddMessage(role, text)
	if role == "user" {
		return c.sess.BuildContext(), nil
	}
	return session.Context{}, nil
}

// input reserves a position at speech onset (or when a text frame arrives).
// ASR may run in parallel. Only publishing the user's words waits for the
// previous input, never for the previous LLM or audio stream.
type input struct {
	sessionID   string
	lifetime    context.Context
	previous    <-chan struct{}
	published   chan struct{}
	reply       context.Context
	cancelReply context.CancelFunc
	textOnly    bool
}

func (c *Conversation) accept(id string) *input {
	c.mu.Lock()
	defer c.mu.Unlock()
	if id == "" || id != c.store.SessionID() {
		return nil
	}
	if c.stopReply != nil {
		c.stopReply()
	}
	reply, cancel := context.WithCancel(c.lifetime)
	in := &input{
		sessionID: id, lifetime: c.lifetime,
		previous: c.lastInput, published: make(chan struct{}),
		reply: reply, cancelReply: cancel,
	}
	c.lastInput = in.published
	c.stopReply = cancel
	return in
}

// finish releases this slot only after its predecessor, even when a
// disconnect leaves it without a complete utterance. Keep the normal path
// synchronous so a following session.end cannot overtake a ready text frame.
func (in *input) finish(publish func()) {
	complete := func() {
		defer close(in.published)
		if in.lifetime.Err() == nil && publish != nil {
			publish()
		}
	}
	if in.previous != nil {
		select {
		case <-in.previous:
		default:
			go func() {
				select {
				case <-in.previous:
				case <-in.lifetime.Done():
				}
				complete()
			}()
			return
		}
	}
	complete()
}
