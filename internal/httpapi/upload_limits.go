package httpapi

import (
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// Bound in-process body buffers and temporary legacy uploads across accounts.
// Durable disk budgets are independently enforced in SQL across API instances.
var mediaWrites = make(chan struct{}, 2)
var mediaCancels = make(chan struct{}, 2)
var partReads = make(chan struct{}, 4)
var partReaderAccounts = struct {
	sync.Mutex
	active map[int64]bool
}{active: make(map[int64]bool)}
var mediaWritesDegraded atomic.Bool

const partReadTimeout = 20 * time.Second

func acquireMediaWrite(w http.ResponseWriter, r *http.Request) (func(), bool) {
	if !mediaWriteAvailable(w) {
		return nil, false
	}
	return acquireMediaSlot(w, r, mediaWrites)
}

func acquireMediaSlot(w http.ResponseWriter, r *http.Request, slots chan struct{}) (func(), bool) {
	select {
	case <-r.Context().Done():
		return nil, false
	case slots <- struct{}{}:
		return func() { <-slots }, true
	default:
		w.Header().Set("Retry-After", "1")
		respond(w, http.StatusTooManyRequests, map[string]any{"error": map[string]string{"code": "upload_busy", "message": "当前上传任务较多，请稍后重试；已上传的分片会保留。"}})
		return nil, false
	}
}

// Keep the read slot through the write so at most four chunk buffers exist,
// without holding a filesystem slot while the client sends its body.
func acquirePartReader(w http.ResponseWriter, r *http.Request) (func(), bool) {
	release, ok := acquireMediaSlot(w, r, partReads)
	if !ok {
		return nil, false
	}
	id := actor(r)
	partReaderAccounts.Lock()
	busy := partReaderAccounts.active[id]
	if !busy {
		partReaderAccounts.active[id] = true
	}
	partReaderAccounts.Unlock()
	if busy {
		release()
		rateLimited(w)
		return nil, false
	}
	return func() {
		partReaderAccounts.Lock()
		delete(partReaderAccounts.active, id)
		partReaderAccounts.Unlock()
		release()
	}, true
}

func mediaWriteAvailable(w http.ResponseWriter) bool {
	if mediaWritesDegraded.Load() {
		respond(w, http.StatusServiceUnavailable, map[string]any{"error": map[string]string{"code": "media_unavailable", "message": "媒体存储需要维护，上传已暂停；已发布内容仍可浏览。"}})
		return false
	}
	return true
}
