package feed

import (
	"strconv"
	"testing"
	"time"
)

func BenchmarkSnapshotChurn(b *testing.B) {
	c := NewMemoryCache()
	for i := 0; i < c.max; i++ {
		c.Set(b.Context(), strconv.Itoa(i), []byte("id"), time.Minute)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.Set(b.Context(), strconv.Itoa(c.max+i), []byte("id"), time.Minute)
	}
}

func TestMemoryEvictionKeepsActiveSnapshot(t *testing.T) {
	c := NewMemoryCache()
	c.max = 2
	for _, k := range []string{"first", "second"} {
		c.Set(t.Context(), k, []byte(k), time.Minute)
	}
	c.GetMany(t.Context(), []string{"first"})
	c.Set(t.Context(), "third", []byte("third"), time.Minute)
	got, _ := c.GetMany(t.Context(), []string{"first", "second", "third"})
	if len(got) != 2 || got["second"] != nil {
		t.Fatalf("wrong eviction: %v", got)
	}
}
