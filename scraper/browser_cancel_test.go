package scraper

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestCloseOnCancel(t *testing.T) {
	cancel := make(chan struct{})
	closed := make(chan struct{})
	var calls atomic.Int32
	closeBrowser := closeOnCancel(cancel, func() {
		calls.Add(1)
		close(closed)
	})
	close(cancel)
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("disconnect did not close the browser")
	}
	closeBrowser()
	if got := calls.Load(); got != 1 {
		t.Fatalf("browser closed %d times, want 1", got)
	}
}

func TestCloseOnCancelAfterNormalClose(t *testing.T) {
	cancel := make(chan struct{})
	var calls atomic.Int32
	closeBrowser := closeOnCancel(cancel, func() { calls.Add(1) })
	closeBrowser()
	close(cancel)
	if got := calls.Load(); got != 1 {
		t.Fatalf("browser closed %d times, want 1", got)
	}
}
