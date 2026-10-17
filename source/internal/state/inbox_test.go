package state

import (
	"fmt"
	"sync"
	"testing"

	"example.edu/6cc545/cw1/internal/ipc"
)

// The supplied inbox keeps the 20 most recent messages, oldest first.
func TestInboxKeepsMostRecent(t *testing.T) {
	b := NewInbox()
	for i := 1; i <= 25; i++ {
		b.Record(ipc.Message{Version: 1, RequestID: fmt.Sprintf("r%02d", i), NodeID: "node-a", Text: "x"})
	}
	got := b.Snapshot()
	if len(got) != 20 || got[0].RequestID != "r06" || got[19].RequestID != "r25" {
		t.Fatalf("retained %d: %s..%s, want 20: r06..r25", len(got), got[0].RequestID, got[len(got)-1].RequestID)
	}
	got[0].Text = "edited"
	if again := b.Snapshot(); again[0].Text != "x" {
		t.Fatal("snapshot shares storage with the inbox")
	}
}

func TestInboxConcurrentRecords(t *testing.T) {
	b := NewInbox()
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			b.Record(ipc.Message{Version: 1, RequestID: fmt.Sprintf("r%d", i), NodeID: "node-a", Text: "x"})
		}(i)
		go func() {
			defer wg.Done()
			if got := b.Snapshot(); len(got) > 20 {
				t.Errorf("retained %d", len(got))
			}
		}()
	}
	wg.Wait()
	if n := len(b.Snapshot()); n != 20 {
		t.Fatalf("retained %d after 100 records, want 20", n)
	}
}
