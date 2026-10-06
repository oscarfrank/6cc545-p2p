package state

import (
	"sync"
	"testing"
)

func TestStatusStartsHealthyAndRejectsUnknownValues(t *testing.T) {
	s := NewStatus()
	if got := s.Get(); got != "healthy" {
		t.Fatalf("initial status %q", got)
	}
	if err := s.Set("degraded"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "ok", "Degraded", " healthy"} {
		if err := s.Set(bad); err == nil {
			t.Errorf("Set(%q) accepted", bad)
		}
	}
	if got := s.Get(); got != "degraded" {
		t.Fatalf("rejected values changed status to %q", got)
	}
}

func TestStatusConcurrentAccess(t *testing.T) {
	s := NewStatus()
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			v := "healthy"
			if i%2 == 0 {
				v = "degraded"
			}
			_ = s.Set(v)
		}(i)
		go func() {
			defer wg.Done()
			if v := s.Get(); v != "healthy" && v != "degraded" {
				t.Errorf("read impossible value %q", v)
			}
		}()
	}
	wg.Wait()
}
