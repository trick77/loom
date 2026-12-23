package ttlcache

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func after(d time.Duration) func(time.Time) time.Time {
	return func(now time.Time) time.Time { return now.Add(d) }
}

func TestCachePrunes(t *testing.T) {
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := New[int](func() time.Time { return clock }, 2)
	fetch := func(context.Context) (int, error) { return 1, nil }
	for _, k := range []string{"a", "b", "c"} {
		if _, err := c.Get(context.Background(), k, after(time.Hour), fetch); err != nil {
			t.Fatal(err)
		}
	}
	if len(c.entries) > 2 {
		t.Fatalf("entries = %d, want at most the limit", len(c.entries))
	}
	// "c" is still kept, and it expires: at the limit, the expired go first
	// and the live entry stays.
	clock = clock.Add(2 * time.Hour)
	for _, k := range []string{"d", "e"} {
		if _, err := c.Get(context.Background(), k, after(24*time.Hour), fetch); err != nil {
			t.Fatal(err)
		}
	}
	_, hasC := c.entries["c"]
	_, hasD := c.entries["d"]
	if hasC || !hasD || len(c.entries) != 2 {
		t.Fatalf("entries = %v, want the expired c pruned and d kept", c.entries)
	}
}

func TestCacheKeepsAnswersNotErrors(t *testing.T) {
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := New[int](func() time.Time { return clock }, 2)
	calls := 0
	fail := errors.New("down")
	fetch := func(context.Context) (int, error) {
		calls++
		if calls == 1 {
			return 0, fail
		}
		return calls, nil
	}
	if _, err := c.Get(context.Background(), "a", after(time.Minute), fetch); !errors.Is(err, fail) {
		t.Fatalf("err = %v", err)
	}
	for range 2 {
		if v, err := c.Get(context.Background(), "a", after(time.Minute), fetch); err != nil || v != 2 {
			t.Fatalf("got %d, %v, want the second fetch kept", v, err)
		}
	}
	if v, ok := c.Peek("a"); !ok || v != 2 {
		t.Fatalf("peek = %d, %v", v, ok)
	}
	clock = clock.Add(time.Minute)
	if _, ok := c.Peek("a"); ok {
		t.Fatal("an expired value was still served")
	}
}

// Concurrent misses share one fetch, and a caller that gives up neither waits
// for it nor fails it for the others.
func TestCacheFoldsConcurrentMisses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New[int](time.Now, 2)
		release := make(chan struct{})
		calls := 0
		fetch := func(ctx context.Context) (int, error) {
			calls++
			<-release
			return 7, ctx.Err()
		}
		quit, cancel := context.WithCancel(context.Background())
		gaveUp := make(chan error, 1)
		go func() {
			_, err := c.Get(quit, "a", after(time.Minute), fetch)
			gaveUp <- err
		}()
		synctest.Wait()
		got := make(chan int, 1)
		go func() {
			v, _ := c.Get(context.Background(), "a", after(time.Minute), fetch)
			got <- v
		}()
		synctest.Wait()
		cancel()
		if err := <-gaveUp; !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled caller: %v", err)
		}
		close(release)
		if v := <-got; v != 7 || calls != 1 {
			t.Fatalf("got %d after %d fetches, want 7 after one", v, calls)
		}
	})
}
