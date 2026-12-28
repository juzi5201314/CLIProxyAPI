package cache

import "testing"

func TestBoundedLRUEvictsLeastRecentlyUsed(t *testing.T) {
	var evicted []string
	cache := NewBoundedLRU[string, string](2, func(key, value string) {
		evicted = append(evicted, key+"="+value)
	})

	if got := cache.GetOrAdd("a", func() string { return "A" }); got != "A" {
		t.Fatalf("first value = %q, want A", got)
	}
	cache.GetOrAdd("b", func() string { return "B" })
	if got, found := cache.Get("a"); !found || got != "A" {
		t.Fatalf("Get(a) = %q/%t, want A/true", got, found)
	}
	cache.GetOrAdd("c", func() string { return "C" })

	if _, found := cache.Get("b"); found {
		t.Fatal("least recently used entry b was not evicted")
	}
	if got := cache.Len(); got != 2 {
		t.Fatalf("Len() = %d, want 2", got)
	}
	if len(evicted) != 1 || evicted[0] != "b=B" {
		t.Fatalf("evicted = %v, want [b=B]", evicted)
	}
}

func TestBoundedLRUSetRefreshesAndEvictsOutsideLock(t *testing.T) {
	var cache *BoundedLRU[string, int]
	var evictions int
	cache = NewBoundedLRU(2, func(key string, value int) {
		evictions++
		if key != "b" || value != 2 || cache.Len() != 2 {
			t.Fatalf("eviction = %q, %d, size = %d", key, value, cache.Len())
		}
	})
	cache.Set("a", 1)
	cache.GetOrAdd("b", func() int { return 2 })
	cache.Set("a", 3)
	cache.Set("c", 4)
	if value, ok := cache.Get("a"); !ok || value != 3 || evictions != 1 {
		t.Fatalf("updated entry = %d/%v, evictions = %d", value, ok, evictions)
	}
}

func TestBoundedLRUCreatesOneValuePerKeyConcurrently(t *testing.T) {
	cache := NewBoundedLRU[string, int](2, nil)
	started := make(chan struct{})
	release := make(chan struct{})
	results := make(chan int, 2)
	creates := make(chan struct{}, 2)

	create := func() int {
		creates <- struct{}{}
		close(started)
		<-release
		return 42
	}
	go func() { results <- cache.GetOrAdd("key", create) }()
	<-started
	go func() { results <- cache.GetOrAdd("key", func() int { creates <- struct{}{}; return 7 }) }()
	close(release)

	for range 2 {
		if got := <-results; got != 42 {
			t.Fatalf("cached value = %d, want 42", got)
		}
	}
	if got := len(creates); got != 1 {
		t.Fatalf("create calls = %d, want 1", got)
	}
}

func TestBoundedLRUPeekDoesNotAffectEvictionOrder(t *testing.T) {
	var evicted []string
	cache := NewBoundedLRU[string, string](2, func(key, value string) {
		evicted = append(evicted, key+"="+value)
	})

	cache.GetOrAdd("a", func() string { return "A" })
	cache.GetOrAdd("b", func() string { return "B" })
	if got, found := cache.Peek("a"); !found || got != "A" {
		t.Fatalf("Peek(a) = %q/%t, want A/true", got, found)
	}
	// Inserting "c" must still evict "a" because Peek must not promote "a".
	cache.GetOrAdd("c", func() string { return "C" })

	if _, found := cache.Peek("a"); found {
		t.Fatal("least recently used entry a was promoted by Peek instead of evicted")
	}
	if got, found := cache.Peek("b"); !found || got != "B" {
		t.Fatalf("Peek(b) = %q/%t, want B/true", got, found)
	}
	if len(evicted) != 1 || evicted[0] != "a=A" {
		t.Fatalf("evicted = %v, want [a=A]", evicted)
	}
}
