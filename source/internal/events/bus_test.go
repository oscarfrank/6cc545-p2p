package events

import (
	"strings"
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
	a, err := b.Subscribe("file.added")
	if err != nil {
		t.Fatal(err)
	}
	c, err := b.Subscribe("file.added")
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
	sub, err := b.Subscribe("file.added")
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
	sub, err := b.Subscribe("file.added")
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
	a, err := b.Subscribe("file.added")
	if err != nil {
		t.Fatal(err)
	}
	other, err := b.Subscribe("file.added")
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
