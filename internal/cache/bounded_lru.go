package cache

import (
	"container/list"
	"sync"
)

type boundedLRUEntry[K comparable, V any] struct {
	key   K
	value V
}

// BoundedLRU stores at most capacity values and evicts the least recently used
// value when a new key crosses the bound. The optional eviction callback runs
// after the cache lock is released.
type BoundedLRU[K comparable, V any] struct {
	mu       sync.Mutex
	capacity int
	entries  map[K]*list.Element
	order    *list.List
	onEvict  func(K, V)
}

func NewBoundedLRU[K comparable, V any](capacity int, onEvict func(K, V)) *BoundedLRU[K, V] {
	if capacity < 1 {
		capacity = 1
	}
	return &BoundedLRU[K, V]{
		capacity: capacity,
		entries:  make(map[K]*list.Element, capacity),
		order:    list.New(),
		onEvict:  onEvict,
	}
}

// GetOrAdd returns the cached value or creates and stores one while holding the
// cache lock. The create function must not call back into this cache.
func (cache *BoundedLRU[K, V]) GetOrAdd(key K, create func() V) V {
	cache.mu.Lock()
	if element, ok := cache.entries[key]; ok {
		cache.order.MoveToFront(element)
		value := element.Value.(boundedLRUEntry[K, V]).value
		cache.mu.Unlock()
		return value
	}

	value := create()
	element := cache.order.PushFront(boundedLRUEntry[K, V]{key: key, value: value})
	cache.entries[key] = element

	var evicted boundedLRUEntry[K, V]
	didEvict := false
	if cache.order.Len() > cache.capacity {
		oldest := cache.order.Back()
		evicted = oldest.Value.(boundedLRUEntry[K, V])
		delete(cache.entries, evicted.key)
		cache.order.Remove(oldest)
		didEvict = true
	}
	cache.mu.Unlock()

	if didEvict && cache.onEvict != nil {
		cache.onEvict(evicted.key, evicted.value)
	}
	return value
}

func (cache *BoundedLRU[K, V]) Get(key K) (V, bool) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if element, ok := cache.entries[key]; ok {
		cache.order.MoveToFront(element)
		return element.Value.(boundedLRUEntry[K, V]).value, true
	}
	var zero V
	return zero, false
}

// Set inserts or updates key with value, moving it to the front and evicting
// the least recently used entry if capacity is exceeded.
func (cache *BoundedLRU[K, V]) Set(key K, value V) {
	cache.mu.Lock()
	if element, ok := cache.entries[key]; ok {
		element.Value = boundedLRUEntry[K, V]{key: key, value: value}
		cache.order.MoveToFront(element)
		cache.mu.Unlock()
		return
	}

	element := cache.order.PushFront(boundedLRUEntry[K, V]{key: key, value: value})
	cache.entries[key] = element

	var evicted boundedLRUEntry[K, V]
	didEvict := false
	if cache.order.Len() > cache.capacity {
		oldest := cache.order.Back()
		evicted = oldest.Value.(boundedLRUEntry[K, V])
		delete(cache.entries, evicted.key)
		cache.order.Remove(oldest)
		didEvict = true
	}
	cache.mu.Unlock()

	if didEvict && cache.onEvict != nil {
		cache.onEvict(evicted.key, evicted.value)
	}
}

// Purge removes all entries from the cache and invokes onEvict for each evicted item.
func (cache *BoundedLRU[K, V]) Purge() {
	cache.mu.Lock()
	var evicted []boundedLRUEntry[K, V]
	if cache.onEvict != nil && len(cache.entries) > 0 {
		evicted = make([]boundedLRUEntry[K, V], 0, len(cache.entries))
		for e := cache.order.Front(); e != nil; e = e.Next() {
			evicted = append(evicted, e.Value.(boundedLRUEntry[K, V]))
		}
	}
	cache.entries = make(map[K]*list.Element, cache.capacity)
	cache.order.Init()
	cache.mu.Unlock()

	for _, item := range evicted {
		cache.onEvict(item.key, item.value)
	}
}

func (cache *BoundedLRU[K, V]) Delete(key K) bool {
	cache.mu.Lock()
	element, ok := cache.entries[key]
	if !ok {
		cache.mu.Unlock()
		return false
	}
	entry := element.Value.(boundedLRUEntry[K, V])
	delete(cache.entries, key)
	cache.order.Remove(element)
	cache.mu.Unlock()

	if cache.onEvict != nil {
		cache.onEvict(entry.key, entry.value)
	}
	return true
}

func (cache *BoundedLRU[K, V]) Len() int {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	return len(cache.entries)
}
