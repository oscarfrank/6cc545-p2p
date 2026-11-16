package events

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type result struct {
	e     Event
	tries int
	err   error
}

// waitForSubscribers polls, with a deadline, until the bus has n subscribers.
func waitForSubscribers(t *testing.T, b *Bus, n int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		b.mu.Lock()
		got := len(b.subscribers)
		b.mu.Unlock()
		if got == n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("subscribers = %d, want %d", got, n)
		}
		time.Sleep(time.Millisecond)
	}
}

func quickPolicy(on func(Event, int, error)) ForwardPolicy {
	return ForwardPolicy{
		Attempts:    3,
		SendTimeout: 50 * time.Millisecond,
		Backoff:     time.Millisecond,
		OnResult:    on,
	}
}

func TestForwardRetriesThenSucceeds(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	results := make(chan result, 1)
	done := make(chan error, 1)
	go func() {
		done <- b.ForwardWith(ctx, KindFileAdded, func(context.Context, Event) error {
			if calls.Add(1) < 3 {
				return errors.New("not yet")
			}
			return nil
		}, quickPolicy(func(e Event, tries int, err error) {
			results <- result{e, tries, err}
		}))
	}()
	waitForSubscribers(t, b, 1)
	want := testEvent("1")
	if _, err := b.Publish(want); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-results:
		if got.e != want || got.tries != 3 || got.err != nil {
			t.Fatalf("result = %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("no result")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker did not stop")
	}
}

func TestForwardDropsAfterAllAttemptsAndContinues(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	results := make(chan result, 2)
	done := make(chan error, 1)
	go func() {
		done <- b.ForwardWith(ctx, KindFileAdded, func(_ context.Context, e Event) error {
			if e.ID == "1" {
				return errors.New("peer down")
			}
			return nil
		}, quickPolicy(func(e Event, tries int, err error) {
			results <- result{e, tries, err}
		}))
	}()
	waitForSubscribers(t, b, 1)
	if _, err := b.Publish(testEvent("1")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Publish(testEvent("2")); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-results:
		if got.e.ID != "1" || got.tries != 3 || got.err == nil {
			t.Fatalf("dropped = %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("event 1 was not dropped")
	}
	select {
	case got := <-results:
		if got.e.ID != "2" || got.tries != 1 || got.err != nil {
			t.Fatalf("continued = %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("event 2 was not sent")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker did not stop")
	}
}

func TestForwardSendHasDeadline(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	results := make(chan result, 1)
	done := make(chan error, 1)
	p := ForwardPolicy{
		Attempts:    2,
		SendTimeout: 50 * time.Millisecond,
		Backoff:     time.Millisecond,
		OnResult: func(e Event, tries int, err error) {
			results <- result{e, tries, err}
		},
	}
	go func() {
		done <- b.ForwardWith(ctx, KindFileAdded, func(ctx context.Context, e Event) error {
			<-ctx.Done()
			return ctx.Err()
		}, p)
	}()
	waitForSubscribers(t, b, 1)
	if _, err := b.Publish(testEvent("slow")); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-results:
		if got.tries != 2 || !errors.Is(got.err, context.DeadlineExceeded) {
			t.Fatalf("result = %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("send was not bounded by its deadline")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker did not stop")
	}
}

func TestForwardStopsWhenCancelledDuringRetry(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	called := make(chan struct{}, 1)
	done := make(chan error, 1)
	p := ForwardPolicy{Attempts: 3, SendTimeout: 50 * time.Millisecond, Backoff: 10 * time.Second}
	go func() {
		done <- b.ForwardWith(ctx, KindFileAdded, func(context.Context, Event) error {
			select {
			case called <- struct{}{}:
			default:
			}
			return errors.New("fail")
		}, p)
	}()
	waitForSubscribers(t, b, 1)
	if _, err := b.Publish(testEvent("1")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-called:
	case <-time.After(time.Second):
		t.Fatal("send was not called")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ForwardWith = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not cut the backoff short")
	}
}

func TestForwardReturnsNilWhenBusCloses(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- b.Forward(context.Background(), KindFileAdded, func(context.Context, Event) error {
			return nil
		})
	}()
	waitForSubscribers(t, b, 1)
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Forward = %v, want nil", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Forward did not return when the bus closed")
	}
}

func TestForwardFromCancelsSubscriptionOnBadPolicy(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	sub, err := b.Subscribe(KindFileAdded)
	if err != nil {
		t.Fatal(err)
	}
	err = ForwardFrom(context.Background(), sub, func(context.Context, Event) error { return nil }, ForwardPolicy{})
	if !errors.Is(err, errBadPolicy) {
		t.Fatalf("ForwardFrom = %v", err)
	}
	select {
	case _, ok := <-sub.C:
		if ok {
			t.Fatal("subscription still open")
		}
	case <-time.After(time.Second):
		t.Fatal("subscription was not closed")
	}
}

func TestForwardRejectsBadPolicyAndClosedBus(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	send := func(context.Context, Event) error { return nil }
	err = b.ForwardWith(ctx, KindFileAdded, send, ForwardPolicy{Attempts: 0, SendTimeout: time.Second})
	if !errors.Is(err, errBadPolicy) {
		t.Fatalf("attempts 0: %v", err)
	}
	err = b.ForwardWith(ctx, KindFileAdded, nil, DefaultForwardPolicy)
	if !errors.Is(err, errBadPolicy) {
		t.Fatalf("nil send: %v", err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	err = b.Forward(ctx, KindFileAdded, send)
	if !errors.Is(err, ErrClosed) {
		t.Fatalf("closed bus: %v", err)
	}
}
