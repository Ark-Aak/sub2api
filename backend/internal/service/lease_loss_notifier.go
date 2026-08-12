package service

import "sync"

// leaseLossNotifier synchronously arms one irreversible ownership loss on every
// attempt currently bound to a managed lease. Its zero value is ready to use.
// Listeners must only publish an in-memory fence; they must not wait for a
// downstream writer or perform storage I/O.
type leaseLossNotifier struct {
	mu        sync.Mutex
	lost      bool
	cause     error
	nextID    uint64
	listeners map[uint64]func(error)
}

func (n *leaseLossNotifier) register(listener func(error)) func() {
	if n == nil || listener == nil {
		return func() {}
	}
	n.mu.Lock()
	if n.lost {
		cause := n.cause
		// Keep register/stop/notify linearized through listener publication. A
		// late binding must have its attempt-local fence armed before register
		// returns, and there is no stop function available to race this call.
		listener(cause)
		n.mu.Unlock()
		return func() {}
	}
	if n.listeners == nil {
		n.listeners = make(map[uint64]func(error))
	}
	n.nextID++
	id := n.nextID
	n.listeners[id] = listener
	n.mu.Unlock()

	var stopOnce sync.Once
	return func() {
		stopOnce.Do(func() {
			n.mu.Lock()
			delete(n.listeners, id)
			n.mu.Unlock()
		})
	}
}

func (n *leaseLossNotifier) notify(cause error, publish func()) bool {
	if n == nil {
		return false
	}
	n.mu.Lock()
	if n.lost {
		n.mu.Unlock()
		return false
	}

	// Invoke listeners while holding mu. This makes an attempt stop race
	// deterministic: either stop removes the listener and cancels that retired
	// attempt first, or loss arms the precise cause first and a later stop cannot
	// replace it with context.Canceled.
	for _, listener := range n.listeners {
		listener(cause)
	}
	n.lost = true
	n.cause = cause
	n.listeners = nil
	// Publish the lease-level lost bit only after every active attempt state has
	// been armed. Callers observing Lost() can therefore never overtake the
	// semantic/terminal fence that corresponds to that loss.
	if publish != nil {
		publish()
	}
	n.mu.Unlock()
	return true
}
