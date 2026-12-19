package httpapi

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"strata/internal/domain"
)

func (s *Server) registerUploadRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/uploads", s.require(http.HandlerFunc(s.createResumableUpload)))
	mux.Handle("GET /api/v1/uploads/{upload}", s.require(http.HandlerFunc(s.resumableUpload)))
	mux.Handle("PUT /api/v1/uploads/{upload}/parts/{part}", s.require(http.HandlerFunc(s.resumablePart)))
	mux.Handle("POST /api/v1/uploads/{upload}/complete", s.require(http.HandlerFunc(s.completeResumableUpload)))
	mux.Handle("DELETE /api/v1/uploads/{upload}", s.require(http.HandlerFunc(s.cancelResumableUpload)))
	mux.Handle("GET /api/v1/me/uploads", s.require(http.HandlerFunc(s.resumableUploads)))
}

func uploadFail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrUploadExpired):
		respond(w, 410, map[string]any{"error": map[string]string{"code": "upload_expired", "message": "上传会话已过期，请取消待完成任务或等待清理后再选择文件。"}})
	case errors.Is(err, domain.ErrUploadQuota):
		respond(w, 409, map[string]any{"error": map[string]string{"code": "upload_quota", "message": "上传空间或任务额度已达到上限，请取消未完成任务，或等待未发布媒体回收。"}})
	case errors.Is(err, domain.ErrUploadUnavailable):
		respond(w, 503, map[string]any{"error": map[string]string{"code": "upload_unavailable", "message": "分片上传服务暂不可用，请稍后重试。"}})
	case errors.Is(err, domain.ErrInvalid):
		reason := strings.TrimPrefix(err.Error(), domain.ErrInvalid.Error()+": ")
		messages := map[string]string{"upload metadata": "文件名称或校验信息无效，请重新选择文件。", "upload mime": "视频支持 MP4/WebM，封面支持 JPG/PNG/WebP。", "upload size": "视频最大 128 MB，封面最大 5 MB，文件不能为空。", "upload id": "上传会话编号无效，请重新选择文件。", "upload part": "上传分片编号或校验信息无效。", "upload part size": "上传分片大小不正确，请重新选择原文件后重试。", "upload checksum": "文件校验不一致，请重新选择原文件后重试。", "upload incomplete": "还有分片未上传完成，请继续上传。", "upload content type": "文件实际格式与声明不一致，请使用有效的视频或图片文件。"}
		if message, ok := messages[reason]; ok {
			respond(w, 400, map[string]any{"error": map[string]string{"code": "invalid_input", "message": message}})
			return
		}
		fail(w, err)
	default:
		fail(w, err)
	}
}

func (s *Server) uploadFiles(w http.ResponseWriter) (domain.UploadFiles, bool) {
	files, ok := s.Media.(domain.UploadFiles)
	if !ok {
		uploadFail(w, domain.ErrUploadUnavailable)
	}
	return files, ok
}
func (s *Server) createResumableUpload(w http.ResponseWriter, r *http.Request) {
	if !mediaWriteAvailable(w) {
		return
	}
	var input domain.UploadInput
	if err := decode(w, r, &input); err != nil {
		uploadFail(w, err)
		return
	}
	files, ok := s.uploadFiles(w)
	if !ok {
		return
	}
	u, err := s.Core.CreateUpload(r.Context(), actor(r), input, files)
	if errors.Is(err, domain.ErrConflict) {
		respond(w, 409, map[string]any{"error": map[string]string{"code": "conflict", "message": "上传状态已变化，请检查待完成任务，待清理结束后再试。"}})
		return
	}
	if err != nil {
		uploadFail(w, err)
		return
	}
	respond(w, 201, u)
}
func (s *Server) resumableUpload(w http.ResponseWriter, r *http.Request) {
	u, err := s.Core.Upload(r.Context(), actor(r), r.PathValue("upload"))
	if err != nil {
		uploadFail(w, err)
		return
	}
	respond(w, 200, u)
}
func (s *Server) resumableUploads(w http.ResponseWriter, r *http.Request) {
	items, err := s.Core.Uploads(r.Context(), actor(r))
	if err != nil {
		uploadFail(w, err)
		return
	}
	respond(w, 200, map[string]any{"items": items})
}
func (s *Server) resumablePart(w http.ResponseWriter, r *http.Request) {
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/octet-stream" {
		uploadFail(w, domain.ErrInvalid)
		return
	}
	number, err := strconv.Atoi(r.PathValue("part"))
	if err != nil || number < 0 || number >= 32 {
		uploadFail(w, domain.ErrInvalid)
		return
	}
	digest := r.Header.Get("X-Chunk-SHA256")
	decoded, err := hex.DecodeString(digest)
	if err != nil || len(decoded) != 32 || digest != strings.ToLower(digest) {
		uploadFail(w, domain.ErrInvalid)
		return
	}
	u, err := s.Core.Upload(r.Context(), actor(r), r.PathValue("upload"))
	if err != nil {
		uploadFail(w, err)
		return
	}
	if u.Status != "receiving" {
		uploadFail(w, domain.ErrConflict)
		return
	}
	if number >= u.PartCount {
		uploadFail(w, domain.ErrInvalid)
		return
	}
	if !mediaWriteAvailable(w) {
		return
	}
	release, ok := acquirePartReader(w, r)
	if !ok {
		return
	}
	defer release()
	files, ok := s.uploadFiles(w)
	if !ok {
		return
	}
	// Buffer at most one 4 MiB part before taking the persistent row lock.
	// A slow network sender must not occupy a SQL transaction while it drips.
	started := time.Now()
	controller := http.NewResponseController(w)
	deadlineErr := controller.SetReadDeadline(started.Add(partReadTimeout))
	if deadlineErr != nil && !errors.Is(deadlineErr, http.ErrNotSupported) {
		fail(w, deadlineErr)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, domain.UploadChunkSize)
	data, err := io.ReadAll(r.Body)
	// Do not reset an expired deadline, which may allow the server to resume
	// reading a stalled body. These requests cannot reuse the connection.
	if deadlineErr == nil && err == nil {
		_ = controller.SetReadDeadline(time.Time{})
	}
	if err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			respond(w, 413, map[string]any{"error": map[string]string{"code": "payload_too_large", "message": "每个上传分片最大为 4 MB，请重新选择原文件重试。"}})
		} else if errors.Is(err, os.ErrDeadlineExceeded) || time.Since(started) >= partReadTimeout {
			w.Header().Set("Connection", "close")
			respond(w, 408, map[string]any{"error": map[string]string{"code": "upload_read_timeout", "message": "读取分片超时，请重试；已上传分片仍会保留。"}})
		} else {
			uploadFail(w, domain.ErrInvalid)
		}
		return
	}
	writeRelease, ok := acquireMediaWrite(w, r)
	if !ok {
		return
	}
	defer writeRelease()
	part, err := s.Core.PutUploadPart(r.Context(), actor(r), r.PathValue("upload"), number, r.Header.Get("X-Chunk-SHA256"), bytes.NewReader(data), files)
	if err != nil {
		uploadFail(w, err)
		return
	}
	respond(w, 200, part)
}
func (s *Server) completeResumableUpload(w http.ResponseWriter, r *http.Request) {
	release, ok := acquireMediaWrite(w, r)
	if !ok {
		return
	}
	defer release()
	files, ok := s.uploadFiles(w)
	if !ok {
		return
	}
	u, err := s.Core.CompleteUpload(r.Context(), actor(r), r.PathValue("upload"), files)
	if err != nil {
		uploadFail(w, err)
		return
	}
	respond(w, 200, map[string]any{"media_path": u.MediaPath, "kind": u.Kind, "status": u.Status})
}
func (s *Server) cancelResumableUpload(w http.ResponseWriter, r *http.Request) {
	var created int64
	if values := r.Header.Values("X-Upload-Created-At"); len(values) != 0 {
		var err error
		created, err = strconv.ParseInt(values[0], 10, 64)
		if len(values) != 1 || err != nil || created <= 0 {
			uploadFail(w, domain.ErrInvalid)
			return
		}
	}
	release, ok := acquireMediaSlot(w, r, mediaCancels)
	if !ok {
		return
	}
	defer release()
	files, ok := s.uploadFiles(w)
	if !ok {
		return
	}
	if err := s.Core.CancelUpload(r.Context(), actor(r), r.PathValue("upload"), created, files); err != nil {
		uploadFail(w, err)
		return
	}
	respond(w, 200, map[string]bool{"ok": true})
}
