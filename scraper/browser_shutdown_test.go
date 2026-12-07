package scraper

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-rod/rod"
)

func TestBrowserRegistryStopClosesActiveBrowser(t *testing.T) {
	r := newBrowserRegistry()
	if !r.startLaunch() {
		t.Fatal("browser launch was rejected before shutdown")
	}
	b := &rod.Browser{}
	var closes atomic.Int32
	r.register(b, func() { closes.Add(1) })
	r.launches.Done()
	closeBrowser := r.closeOnCancel(b, nil)
	r.stop()
	closeBrowser()
	if got := closes.Load(); got != 1 {
		t.Fatalf("browser closed %d times, want 1", got)
	}
	if r.startLaunch() {
		t.Fatal("new browser launch accepted after shutdown")
	}
}

func TestBrowserRegistryStopWaitsForLaunch(t *testing.T) {
	r := newBrowserRegistry()
	if !r.startLaunch() {
		t.Fatal("browser launch was rejected before shutdown")
	}
	finished := make(chan struct{})
	go func() {
		r.stop()
		close(finished)
	}()
	<-r.done
	select {
	case <-finished:
		t.Fatal("shutdown returned before browser launch finished")
	default:
	}
	var closes atomic.Int32
	r.register(&rod.Browser{}, func() { closes.Add(1) })
	r.launches.Done()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not finish after browser launch")
	}
	if got := closes.Load(); got != 1 {
		t.Fatalf("late browser closed %d times, want 1", got)
	}
}
