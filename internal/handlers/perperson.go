package handlers

import (
	"context"
	"sync"
)

// atOnce is how many uploads and crops the server takes from one person at a
// time, and how many saves. Images are processed one by one for everybody,
// so nobody gets more than two places in the queue. And all of them are held
// in memory until they're done.
const atOnce = 2

// perPerson makes people wait for their own earlier requests. The zero value
// is ready to use.
type perPerson struct {
	mu    sync.Mutex
	lines map[int64]*line
}

type line struct {
	slots chan struct{}
	n     int // requests that have a slot or wait for one
}

// take waits until the person has fewer than atOnce requests under way,
// or ctx ends. The caller has to call done.
func (p *perPerson) take(ctx context.Context, person int64) (done func(), err error) {
	p.mu.Lock()
	l := p.lines[person]
	if l == nil {
		l = &line{slots: make(chan struct{}, atOnce)}
		if p.lines == nil {
			p.lines = map[int64]*line{}
		}
		p.lines[person] = l
	}
	l.n++
	p.mu.Unlock()

	leave := func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if l.n--; l.n == 0 {
			delete(p.lines, person)
		}
	}
	select {
	case l.slots <- struct{}{}:
		return func() { <-l.slots; leave() }, nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
}
