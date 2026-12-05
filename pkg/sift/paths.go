package sift

import (
	"slices"
	"strconv"
)

// isSimpleKey reports whether key can be appended with dot notation without ambiguity.
func isSimpleKey(key string) bool {
	if len(key) == 0 {
		return false
	}
	for i := 0; i < len(key); i++ {
		b := key[i]
		if b < 0x20 || b == '.' || b == '[' || b == ']' || b == '"' || b == '\\' {
			return false
		}
	}
	return true
}

// joinPath builds a canonical dot-bracket path from prefix and key.
func joinPath(prefix, key string) string {
	if isSimpleKey(key) {
		if prefix == "" {
			return key
		}
		return prefix + "." + key
	}
	return prefix + "[" + strconv.Quote(key) + "]"
}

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
