package common

import (
	"sync"
	"time"
)

// A fresh channel per busy period allows a late refund to start while a
// shutdown waiter is returning, without reusing a WaitGroup during Wait.
var refunds struct {
	sync.Mutex
	active int
	idle   chan struct{}
}

func BeginAsyncRefund() {
	refunds.Lock()
	defer refunds.Unlock()
	if refunds.active == 0 {
		refunds.idle = make(chan struct{})
	}
	refunds.active++
}

func EndAsyncRefund() {
	refunds.Lock()
	defer refunds.Unlock()
	refunds.active--
	if refunds.active == 0 {
		close(refunds.idle)
	}
}

func WaitAsyncRefunds(timeout time.Duration) bool {
	refunds.Lock()
	idle := refunds.idle
	refunds.Unlock()
	if idle == nil {
		return true
	}
	if timeout <= 0 {
		<-idle
		return true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-idle:
		return true
	case <-timer.C:
		return false
	}
}
