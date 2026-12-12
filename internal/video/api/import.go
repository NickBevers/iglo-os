package api

import (
	"strconv"

	"iglo/internal/video"
)

func readImportBody(r *request, input any) error {
	if r.ContentLength > video.ImportMaxBytes {
		return video.ErrImportTooLarge
	}
	return readBodyLimit(r, input, video.ImportMaxBytes)
}

func (s *Server) previewImport(r *request) error {
	var input video.ImportInput
	if err := readImportBody(r, &input); err != nil {
		return err
	}
	result, err := s.store.PreviewImport(r.Context(), input)
	if err == nil {
		r.json(200, result)
	}
	return err
}

func (s *Server) applyImport(r *request) error {
	var input video.ImportRequest
	if err := readImportBody(r, &input); err != nil {
		return err
	}
	s.mutation.Lock()
	result, err := s.store.ApplyImport(r.Context(), input)
	s.mutation.Unlock()
	if err == nil {
		r.json(200, result)
	}
	return err
}

func (s *Server) imports(r *request) error {
	var before int64
	if value := r.query.Get("before"); value != "" {
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n <= 0 {
			return video.ErrInvalidRequest
		}
		before = n
	}
	result, err := s.store.Imports(r.Context(), before)
	if err == nil {
		r.json(200, result)
	}
	return err
}

func (s *Server) rollbackImport(r *request) error {
	id := r.PathValue("import_id")
	if !video.ValidImportID(id) {
		return video.ErrImportNotFound
	}
	s.mutation.Lock()
	result, err := s.store.RollbackImport(r.Context(), id)
	s.mutation.Unlock()
	if err == nil {
		r.json(200, result)
	}
	return err
}
