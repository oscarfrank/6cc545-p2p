package events

import (
	"context"
	"errors"
	"time"
)

// ForwardPolicy bounds the work Forward does for each event.
type ForwardPolicy struct {
	Attempts    int           // tries per event, 1-10
	SendTimeout time.Duration // deadline for each try
	Backoff     time.Duration // pause between tries
	// OnResult, if set, is called once per event with the number of tries and
	// the final error (nil = sent). It runs on the worker, so it must be quick.
	OnResult func(e Event, tries int, err error)
}

// DefaultForwardPolicy: 3 tries, 2 s each, 200 ms apart. At most about 6.4 s
// is spent on one event before it is dropped.
var DefaultForwardPolicy = ForwardPolicy{Attempts: 3, SendTimeout: 2 * time.Second, Backoff: 200 * time.Millisecond}

var errBadPolicy = errors.New("forward policy: attempts must be 1-10, send timeout above 0, backoff not negative")

func (p ForwardPolicy) check(send func(context.Context, Event) error) error {
	if send == nil || p.Attempts < 1 || p.Attempts > 10 || p.SendTimeout <= 0 || p.Backoff < 0 {
		return errBadPolicy
	}
	return nil
}

// Forward is an assessed adapter loop. The send callback uses the student's
// current transport; in the final system it MUST authenticate/encrypt peer traffic.
func (b *Bus) Forward(ctx context.Context, topic string, send func(context.Context, Event) error) error {
	return b.ForwardWith(ctx, topic, send, DefaultForwardPolicy)
}

// ForwardWith subscribes once and hands each event to send, retrying within
// p. It returns ctx.Err() when ctx ends and nil when the bus closes.
func (b *Bus) ForwardWith(ctx context.Context, topic string, send func(context.Context, Event) error, p ForwardPolicy) error {
	if err := p.check(send); err != nil {
		return err
	}
	sub, err := b.Subscribe(topic)
	if err != nil {
		return err
	}
	return ForwardFrom(ctx, sub, send, p)
}

// ForwardFrom runs the forward loop on a subscription the caller already
// holds, so the caller knows it is subscribed before anything is published.
// It always cancels sub before returning.
func ForwardFrom(ctx context.Context, sub *Subscription, send func(context.Context, Event) error, p ForwardPolicy) error {
	defer sub.Cancel()
	if err := p.check(send); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case e, ok := <-sub.C:
			if !ok {
				return nil
			}
			tries, err := deliver(ctx, e, send, p)
			if p.OnResult != nil {
				p.OnResult(e, tries, err)
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
	}
}

// deliver tries send up to p.Attempts times. Each try gets its own deadline;
// a cancelled ctx stops the retries at once.
func deliver(ctx context.Context, e Event, send func(context.Context, Event) error, p ForwardPolicy) (int, error) {
	var err error
	for try := 1; try <= p.Attempts; try++ {
		sendCtx, cancel := context.WithTimeout(ctx, p.SendTimeout)
		err = send(sendCtx, e)
		cancel()
		if err == nil {
			return try, nil
		}
		if try == p.Attempts || ctx.Err() != nil {
			return try, err
		}
		timer := time.NewTimer(p.Backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return try, err
		case <-timer.C:
		}
	}
	return p.Attempts, err
}
