package events

import "context"

// Forward is an assessed adapter loop. The send callback uses the student's
// current transport; in the final system it MUST authenticate/encrypt peer traffic.
func (b *Bus) Forward(ctx context.Context, topic string, send func(context.Context, Event) error) error {
	// TODO 6.7: subscribe once, defer Cancel, select on context/channel, give
	// each send a finite deadline. Return on closure/cancellation; define bounded
	// retry/drop behaviour. Caller owns the worker count and waits on shutdown.
	return ErrNotImplemented
}
