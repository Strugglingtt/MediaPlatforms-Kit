package scraper

import (
	"sync"

	"github.com/go-rod/rod"
)

type browserSession struct {
	close func()
	done  chan struct{}
}

type browserRegistry struct {
	sync.Mutex
	stopping bool
	launches sync.WaitGroup
	active   map[*rod.Browser]*browserSession
	done     chan struct{}
	stopOnce sync.Once
}

func newBrowserRegistry() *browserRegistry {
	return &browserRegistry{active: make(map[*rod.Browser]*browserSession), done: make(chan struct{})}
}

var browserService = newBrowserRegistry()

func BrowserServiceDone() <-chan struct{} { return browserService.done }

func (r *browserRegistry) startLaunch() bool {
	r.Lock()
	defer r.Unlock()
	if r.stopping {
		return false
	}
	r.launches.Add(1)
	return true
}

func (r *browserRegistry) register(b *rod.Browser, cleanup func()) {
	session := &browserSession{done: make(chan struct{})}
	session.close = closeOnCancel(nil, func() {
		cleanup()
		r.Lock()
		delete(r.active, b)
		r.Unlock()
		close(session.done)
	})
	r.Lock()
	stopping := r.stopping
	if !stopping {
		r.active[b] = session
	}
	r.Unlock()
	if stopping {
		session.close()
	}
}

func (r *browserRegistry) closeOnCancel(b *rod.Browser, cancel <-chan struct{}) func() {
	r.Lock()
	session := r.active[b]
	r.Unlock()
	if session == nil {
		return func() {}
	}
	if cancel != nil {
		go func() {
			select {
			case <-cancel:
				session.close()
			case <-session.done:
			}
		}()
	}
	return session.close
}

// CloseAllBrowsers prevents new launches and closes every active scraper browser.
func CloseAllBrowsers() {
	browserService.stop()
}

func (r *browserRegistry) stop() {
	r.Lock()
	r.stopping = true
	r.Unlock()
	r.stopOnce.Do(func() { close(r.done) })
	r.launches.Wait()
	r.Lock()
	closers := make([]func(), 0, len(r.active))
	for _, session := range r.active {
		closers = append(closers, session.close)
	}
	r.Unlock()
	for _, closeBrowser := range closers {
		closeBrowser()
	}
}
