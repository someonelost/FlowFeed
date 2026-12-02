package httpapi

import (
	"net/http"
	"sync/atomic"
)

// Bound in-process body buffers and temporary legacy uploads across accounts.
// Durable disk budgets are independently enforced in SQL across API instances.
var mediaWrites = make(chan struct{}, 2)
var mediaWritesDegraded atomic.Bool

func acquireMediaWrite(w http.ResponseWriter, r *http.Request) (func(), bool) {
	if mediaWritesDegraded.Load() {
		respond(w, http.StatusServiceUnavailable, map[string]any{"error": map[string]string{"code": "media_unavailable", "message": "媒体存储需要维护，上传已暂停；已发布内容仍可浏览。"}})
		return nil, false
	}
	select {
	case <-r.Context().Done():
		return nil, false
	case mediaWrites <- struct{}{}:
		return func() { <-mediaWrites }, true
	default:
		w.Header().Set("Retry-After", "1")
		respond(w, http.StatusTooManyRequests, map[string]any{"error": map[string]string{"code": "upload_busy", "message": "当前上传任务较多，请稍后重试；已上传的分片会保留。"}})
		return nil, false
	}
}
