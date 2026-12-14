package videosvc

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
)

func cataloguePath(path, query string) string {
	path = "catalogue/" + path
	if query != "" {
		path += "?" + query
	}
	return path
}

func (s *Service) Catalogue(ctx context.Context, path, query string) (json.RawMessage, error) {
	return read[json.RawMessage](ctx, s, http.MethodGet, cataloguePath(path, query), nil)
}

type CatalogueImage struct {
	Data        []byte
	ETag        string
	NotModified bool
}

func (s *Service) CatalogueArtwork(ctx context.Context, path, query, etag string, maxBytes int64) (CatalogueImage, error) {
	guest, err := s.connect(ctx)
	if err != nil {
		return CatalogueImage{}, err
	}
	res, err := s.client.controlRequest(ctx, guest, http.MethodGet, cataloguePath(path, query), nil, etag)
	if err != nil {
		s.recoverConnection(err)
		return CatalogueImage{}, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotModified && etag != "" {
		return CatalogueImage{ETag: res.Header.Get("ETag"), NotModified: true}, nil
	}
	if res.StatusCode != http.StatusOK {
		err := controlError(res, io.LimitReader(res.Body, 1<<20), true)
		s.recoverConnection(err)
		return CatalogueImage{}, err
	}
	if res.ContentLength > maxBytes || res.Header.Get("Content-Type") != "image/jpeg" {
		return CatalogueImage{}, badResponse()
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes || http.DetectContentType(data) != "image/jpeg" {
		return CatalogueImage{}, badResponse()
	}
	return CatalogueImage{Data: data, ETag: res.Header.Get("ETag")}, nil
}
