package sift

import "slices"

// keySet maintains an insertion-ordered, deduplicated set of keys.
type keySet struct {
	seen map[string]struct{}
	list []string
}

func newKeySet() *keySet {
	return &keySet{
		seen: make(map[string]struct{}),
		list: make([]string, 0),
	}
}

func (k *keySet) Add(key string) bool {
	if _, exists := k.seen[key]; exists {
		return false
	}
	k.seen[key] = struct{}{}
	k.list = append(k.list, key)
	return true
}

func (k *keySet) Len() int {
	return len(k.list)
}

func (k *keySet) Reset() {
	if len(k.list) == 0 {
		return
	}
	clear(k.seen)
	k.list = k.list[:0]
}

func (k *keySet) Items() []string {
	if len(k.list) == 0 {
		return []string{}
	}
	return slices.Clone(k.list)
}
