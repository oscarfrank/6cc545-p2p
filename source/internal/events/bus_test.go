package events

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSubscribeRejectsBadTopics(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	for _, topic := range []string{"", strings.Repeat("a", MaxTopicBytes+1)} {
		sub, err := b.Subscribe(topic)
		if err == nil || sub != nil {
			t.Fatalf("Subscribe(%d bytes) = %#v, %v", len(topic), sub, err)
		}
	}
	if len(b.subscribers) != 0 {
		t.Fatalf("rejected topics stored %d subscribers", len(b.subscribers))
	}
	sub, err := b.Subscribe(strings.Repeat("a", MaxTopicBytes))
	if err != nil || sub == nil || sub.C == nil {
		t.Fatalf("64-byte topic: sub=%v err=%v", sub, err)
	}
}

func TestSubscribeGivesEachSubscriberItsOwnChannel(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	a, err := b.Subscribe(KindFileAdded)
	if err != nil {
		t.Fatal(err)
	}
	c, err := b.Subscribe(KindFileAdded)
	if err != nil {
		t.Fatal(err)
	}
	if a.C == nil || c.C == nil || a.C == c.C {
		t.Fatal("subscribers share a channel")
	}
	if len(b.subscribers) != 2 {
		t.Fatalf("subscribers = %d, want 2", len(b.subscribers))
	}
}

func TestCancelClosesChannel(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := b.Subscribe(KindFileAdded)
	if err != nil {
		t.Fatal(err)
	}
	sub.Cancel()
	select {
	case _, ok := <-sub.C:
		if ok {
			t.Fatal("cancel left the channel open")
		}
	case <-time.After(time.Second):
		t.Fatal("read after cancel did not return")
	}
}

func TestCancelIsIdempotent(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := b.Subscribe(KindFileAdded)
	if err != nil {
		t.Fatal(err)
	}
	sub.Cancel()
	sub.Cancel()
	sub.Cancel()
	if len(b.subscribers) != 0 {
		t.Fatalf("subscribers = %d, want 0", len(b.subscribers))
	}
}

func TestCancelOnlyRemovesItsOwnSubscription(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	a, err := b.Subscribe(KindFileAdded)
	if err != nil {
		t.Fatal(err)
	}
	other, err := b.Subscribe(KindFileAdded)
	if err != nil {
		t.Fatal(err)
	}
	a.Cancel()
	if len(b.subscribers) != 1 {
		t.Fatalf("subscribers = %d, want 1", len(b.subscribers))
	}
	select {
	case _, ok := <-a.C:
		if ok {
			t.Fatal("cancelled channel still open")
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled channel did not close")
	}
	select {
	case got, ok := <-other.C:
		t.Fatalf("other channel ready: got=%+v open=%v", got, ok)
	default:
	}
}

func TestPublishRejectsInvalidEvents(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := b.Subscribe(KindFileAdded)
	if err != nil {
		t.Fatal(err)
	}
	valid := testEvent("ok")
	cases := []Event{
		{},
		{ID: strings.Repeat("a", MaxEventIDBytes+1), Kind: valid.Kind, Origin: valid.Origin, Name: valid.Name},
		{ID: valid.ID, Kind: "", Origin: valid.Origin, Name: valid.Name},
		{ID: valid.ID, Kind: strings.Repeat("k", MaxTopicBytes+1), Origin: valid.Origin, Name: valid.Name},
		{ID: valid.ID, Kind: valid.Kind, Origin: "bad id!", Name: valid.Name},
		{ID: valid.ID, Kind: valid.Kind, Origin: strings.Repeat("n", 33), Name: valid.Name},
		{ID: valid.ID, Kind: valid.Kind, Origin: valid.Origin, Name: "a/b"},
		{ID: valid.ID, Kind: valid.Kind, Origin: valid.Origin, Name: ".."},
		{ID: valid.ID, Kind: valid.Kind, Origin: valid.Origin, Name: ""},
	}
	for _, e := range cases {
		d, err := b.Publish(e)
		if !errors.Is(err, ErrInvalidEvent) || d != (Delivery{}) {
			t.Fatalf("Publish(%+v) = %+v, %v", e, d, err)
		}
		select {
		case got, ok := <-sub.C:
			t.Fatalf("invalid event queued: got=%+v open=%v", got, ok)
		default:
		}
	}
}

func TestPublishFanOutAndTopicFilter(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	a, err := b.Subscribe(KindFileAdded)
	if err != nil {
		t.Fatal(err)
	}
	c, err := b.Subscribe(KindFileAdded)
	if err != nil {
		t.Fatal(err)
	}
	other, err := b.Subscribe("peer.expired")
	if err != nil {
		t.Fatal(err)
	}
	want := testEvent("1")
	d, err := b.Publish(want)
	if err != nil || d != (Delivery{Delivered: 2}) {
		t.Fatalf("Publish = %+v, %v", d, err)
	}
	if got := mustRecv(t, a); got != want {
		t.Fatalf("first subscriber got %+v", got)
	}
	if got := mustRecv(t, c); got != want {
		t.Fatalf("second subscriber got %+v", got)
	}
	select {
	case got, ok := <-other.C:
		t.Fatalf("other topic received %+v open=%v", got, ok)
	default:
	}
}

func TestFanOutIsNotWorkSharing(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	a, err := b.Subscribe(KindFileAdded)
	if err != nil {
		t.Fatal(err)
	}
	c, err := b.Subscribe(KindFileAdded)
	if err != nil {
		t.Fatal(err)
	}
	var want [3]Event
	for i, id := range []string{"1", "2", "3"} {
		want[i] = testEvent(id)
		d, err := b.Publish(want[i])
		if err != nil || d != (Delivery{Delivered: 2}) {
			t.Fatalf("Publish %s = %+v, %v", id, d, err)
		}
	}
	for i, sub := range []*Subscription{a, c} {
		for n := 0; n < 3; n++ {
			if got := mustRecv(t, sub); got != want[n] {
				t.Fatalf("subscriber %d event %d = %+v, want %+v", i, n, got, want[n])
			}
		}
	}
}

func TestFullQueueDropsNewestForThatSubscriberOnly(t *testing.T) {
	b, err := New(1)
	if err != nil {
		t.Fatal(err)
	}
	slow, err := b.Subscribe(KindFileAdded)
	if err != nil {
		t.Fatal(err)
	}
	fast, err := b.Subscribe(KindFileAdded)
	if err != nil {
		t.Fatal(err)
	}
	first := testEvent("1")
	d, err := b.Publish(first)
	if err != nil || d != (Delivery{Delivered: 2}) {
		t.Fatalf("first Publish = %+v, %v", d, err)
	}
	if got := mustRecv(t, fast); got != first {
		t.Fatalf("fast got %+v, want %+v", got, first)
	}
	second := testEvent("2")
	result := make(chan Delivery, 1)
	failure := make(chan error, 1)
	go func() {
		d, err := b.Publish(second)
		result <- d
		failure <- err
	}()
	select {
	case d := <-result:
		if err := <-failure; err != nil || d != (Delivery{Delivered: 1, Dropped: 1}) {
			t.Fatalf("second Publish = %+v, %v", d, err)
		}
	case <-time.After(time.Second):
		t.Fatal("full queue blocked the publisher")
	}
	if got := mustRecv(t, fast); got != second {
		t.Fatalf("fast got %+v, want %+v", got, second)
	}
	if got := mustRecv(t, slow); got != first {
		t.Fatalf("slow got %+v, want %+v", got, first)
	}
	select {
	case got, ok := <-slow.C:
		t.Fatalf("slow queue had another event: %+v open=%v", got, ok)
	default:
	}
}

func TestPublishWithNoSubscribers(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	d, err := b.Publish(testEvent("1"))
	if err != nil || d != (Delivery{}) {
		t.Fatalf("Publish = %+v, %v", d, err)
	}
}

func TestCloseClosesEverySubscription(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	topics := []string{KindFileAdded, KindFileAdded, "peer.expired"}
	subs := make([]*Subscription, len(topics))
	for i, topic := range topics {
		subs[i], err = b.Subscribe(topic)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	for i, sub := range subs {
		select {
		case _, ok := <-sub.C:
			if ok {
				t.Fatalf("subscription %d still open", i)
			}
		case <-time.After(time.Second):
			t.Fatalf("subscription %d did not close", i)
		}
	}
	if len(b.subscribers) != 0 {
		t.Fatalf("subscribers = %d, want 0", len(b.subscribers))
	}
}

func TestCloseIsIdempotent(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPublishAndSubscribeAfterClose(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	d, err := b.Publish(testEvent("1"))
	if !errors.Is(err, ErrClosed) || d != (Delivery{}) {
		t.Fatalf("Publish = %+v, %v", d, err)
	}
	sub, err := b.Subscribe(KindFileAdded)
	if !errors.Is(err, ErrClosed) || sub != nil {
		t.Fatalf("Subscribe = %v, %v", sub, err)
	}
}

func TestCancelBeforePublishDeliversNothing(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	a, err := b.Subscribe(KindFileAdded)
	if err != nil {
		t.Fatal(err)
	}
	other, err := b.Subscribe(KindFileAdded)
	if err != nil {
		t.Fatal(err)
	}
	a.Cancel()
	want := testEvent("1")
	d, err := b.Publish(want)
	if err != nil || d != (Delivery{Delivered: 1}) {
		t.Fatalf("Publish = %+v, %v", d, err)
	}
	if got := mustRecv(t, other); got != want {
		t.Fatalf("B got %+v", got)
	}
	select {
	case _, ok := <-a.C:
		if ok {
			t.Fatal("cancelled subscriber received an event")
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled channel did not close")
	}
}

func TestCancelAfterCloseIsSafe(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := b.Subscribe(KindFileAdded)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	sub.Cancel()
	sub.Cancel()
}

func TestQueuedEventsReadableAfterCancelAndClose(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	a, err := b.Subscribe(KindFileAdded)
	if err != nil {
		t.Fatal(err)
	}
	first, second := testEvent("1"), testEvent("2")
	for _, e := range []Event{first, second} {
		d, err := b.Publish(e)
		if err != nil || d != (Delivery{Delivered: 1}) {
			t.Fatalf("Publish %+v = %+v, %v", e, d, err)
		}
	}
	a.Cancel()
	if got := mustRecv(t, a); got != first {
		t.Fatalf("A first = %+v", got)
	}
	if got := mustRecv(t, a); got != second {
		t.Fatalf("A second = %+v", got)
	}
	select {
	case _, ok := <-a.C:
		if ok {
			t.Fatal("A still open after its queued events")
		}
	case <-time.After(time.Second):
		t.Fatal("A did not close")
	}

	other, err := b.Subscribe(KindFileAdded)
	if err != nil {
		t.Fatal(err)
	}
	third := testEvent("3")
	d, err := b.Publish(third)
	if err != nil || d != (Delivery{Delivered: 1}) {
		t.Fatalf("Publish 3 = %+v, %v", d, err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if got := mustRecv(t, other); got != third {
		t.Fatalf("B got %+v", got)
	}
	select {
	case _, ok := <-other.C:
		if ok {
			t.Fatal("B still open after Close")
		}
	case <-time.After(time.Second):
		t.Fatal("B did not close")
	}
}

func TestPublishWhileSubscribersJoinAndLeave(t *testing.T) {
	b, err := New(4)
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var publishers sync.WaitGroup
	var churners sync.WaitGroup

	sub, err := b.Subscribe(KindFileAdded)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		for range sub.C {
		}
		close(done)
	}()

	for i := 0; i < 4; i++ {
		publishers.Add(1)
		go func() {
			defer publishers.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				_, err := b.Publish(testEvent("p"))
				if err != nil && !errors.Is(err, ErrClosed) {
					t.Error(err)
				}
			}
		}()
	}

	for i := 0; i < 4; i++ {
		churners.Add(1)
		go func() {
			defer churners.Done()
			for n := 0; n < 200; n++ {
				s, err := b.Subscribe(KindFileAdded)
				if errors.Is(err, ErrClosed) {
					return
				}
				if err != nil {
					t.Error(err)
					return
				}
				select {
				case <-s.C:
				default:
				}
				s.Cancel()
				s.Cancel()
			}
		}()
	}

	churners.Wait()
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	close(stop)
	publishers.Wait()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("subscriber did not stop after Close")
	}
	if _, err := b.Publish(testEvent("late")); !errors.Is(err, ErrClosed) {
		t.Fatalf("publish after close: %v", err)
	}
}

func testEvent(id string) Event {
	return Event{ID: id, Kind: KindFileAdded, Origin: "node-a", Name: id + ".txt"}
}

func mustRecv(t *testing.T, s *Subscription) Event {
	t.Helper()
	select {
	case got, ok := <-s.C:
		if !ok {
			t.Fatal("channel closed")
		}
		return got
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for event")
		return Event{}
	}
}
