package httpapi

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"strata/internal/domain"
	"strata/internal/media"
)

func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	release, ok := acquireMediaWrite(w, r)
	if !ok {
		return
	}
	defer release()
	if err := s.Core.CheckMediaAdmission(r.Context(), actor(r), 1); err != nil {
		uploadFail(w, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, media.MaxVideoSize+media.MaxCoverSize+(1<<20))
	reader, err := r.MultipartReader()
	if err != nil {
		fail(w, domain.ErrInvalid)
		return
	}
	paths := map[string]string{}
	files, managed := s.Media.(domain.MediaFiles)
	complete := false
	defer func() {
		if complete || !managed {
			return
		}
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, path := range paths {
			if err := s.Core.ReleaseMedia(cleanup, actor(r), path, files); err != nil {
				mediaWritesDegraded.Store(true)
				if s.Metrics != nil {
					s.Metrics.MediaWritesDisabled.Store(true)
				}
				slog.Error("legacy media cleanup failed; media writes disabled until reconciliation and restart", "error", err)
			}
		}
	}()
	for i := 0; ; i++ {
		p, e := reader.NextPart()
		if e == io.EOF {
			break
		}
		if e != nil || i >= 2 {
			if p != nil {
				_ = p.Close()
			}
			fail(w, fmt.Errorf("%w: malformed or excessive multipart parts", domain.ErrInvalid))
			return
		}
		kind := p.FormName()
		if (kind != "video" && kind != "cover") || paths[kind] != "" {
			p.Close()
			fail(w, domain.ErrInvalid)
			return
		}
		path, e := s.Media.Save(actor(r), kind, p)
		p.Close()
		if e != nil {
			fail(w, fmt.Errorf("%w: %s", domain.ErrInvalid, e))
			return
		}
		paths[kind] = path
		if !managed {
			respond(w, 503, map[string]any{"error": map[string]string{"code": "unavailable", "message": "媒体预算服务暂不可用，请稍后重试。"}})
			return
		}
		size, e := files.MediaSize(actor(r), path)
		if e == nil {
			e = s.Core.AdoptMedia(r.Context(), actor(r), path, size)
		}
		if e != nil {
			uploadFail(w, e)
			return
		}
	}
	if paths["video"] == "" {
		fail(w, fmt.Errorf("%w: video file required", domain.ErrInvalid))
		return
	}
	complete = true
	respond(w, 201, map[string]string{"media_path": paths["video"], "cover_path": paths["cover"]})
}
func (s *Server) publish(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		MediaPath   string `json:"media_path"`
		CoverPath   string `json:"cover_path"`
		RequestID   string `json:"request_id"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, err)
		return
	}
	input := domain.Video{Title: in.Title, Description: in.Description, MediaPath: in.MediaPath, CoverPath: in.CoverPath}
	var v domain.Video
	var err error
	if in.RequestID != "" {
		v, err = s.Core.PublishVideoOnce(r.Context(), actor(r), input, in.RequestID)
	} else {
		v, err = s.Core.PublishVideo(r.Context(), actor(r), input)
	}
	if err != nil {
		fail(w, err)
		return
	}
	_ = s.Feed.Invalidate(r.Context(), v.ID)
	respond(w, 201, v)
}
func (s *Server) video(w http.ResponseWriter, r *http.Request) {
	vid, err := id(r)
	if err != nil {
		fail(w, err)
		return
	}
	v, err := s.Repo.Video(r.Context(), vid)
	if err != nil {
		fail(w, err)
		return
	}
	if v.Status != "published" {
		fail(w, domain.ErrNotFound)
		return
	}
	respond(w, 200, v)
}
func (s *Server) deleteVideo(w http.ResponseWriter, r *http.Request) {
	vid, err := id(r)
	if err != nil {
		fail(w, err)
		return
	}
	if err = s.Core.DeleteVideo(r.Context(), actor(r), vid); err != nil {
		fail(w, err)
		return
	}
	_ = s.Feed.Invalidate(r.Context(), vid)
	respond(w, 200, map[string]bool{"ok": true})
}
