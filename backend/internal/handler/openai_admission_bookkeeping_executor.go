package handler

const openAIAdmissionBookkeepingMaxAsync = 32

// openAIAdmissionBookkeepingExecutor bounds detached terminal bookkeeping
// goroutines without delaying owner-sensitive work in a queue. Once all async
// slots are occupied, submit applies caller-runs backpressure so a half-open
// probe completion or sticky commit signal is never dropped or started after
// its lease has already expired.
type openAIAdmissionBookkeepingExecutor struct {
	asyncSlots chan struct{}
}

func newOpenAIAdmissionBookkeepingExecutor(maxAsync int) *openAIAdmissionBookkeepingExecutor {
	if maxAsync < 1 {
		maxAsync = 1
	}
	return &openAIAdmissionBookkeepingExecutor{
		asyncSlots: make(chan struct{}, maxAsync),
	}
}

// submit reports whether task was detached. A false result means task was run
// to completion by the caller; it never means that the task was discarded.
func (e *openAIAdmissionBookkeepingExecutor) submit(task func()) bool {
	if task == nil {
		return false
	}
	if e == nil || e.asyncSlots == nil {
		task()
		return false
	}
	select {
	case e.asyncSlots <- struct{}{}:
		go func() {
			defer func() { <-e.asyncSlots }()
			task()
		}()
		return true
	default:
		task()
		return false
	}
}

var openAIAdmissionBookkeeping = newOpenAIAdmissionBookkeepingExecutor(openAIAdmissionBookkeepingMaxAsync)
