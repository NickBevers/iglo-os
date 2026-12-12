package videosvc

import (
	"context"
	"net/http"
	"strconv"

	"iglo/internal/video"
)

func (s *Service) PreviewImport(ctx context.Context, input video.ImportInput) (video.ImportPreview, error) {
	return read[video.ImportPreview](ctx, s, http.MethodPost, "import/preview", input)
}

func (s *Service) ApplyImport(ctx context.Context, input video.ImportRequest) (video.ImportResult, error) {
	return mutate[video.ImportResult](ctx, s, http.MethodPost, "import", input)
}

func (s *Service) Imports(ctx context.Context, before int64) (video.ImportHistory, error) {
	path := "imports"
	if before > 0 {
		path += "?before=" + strconv.FormatInt(before, 10)
	}
	return read[video.ImportHistory](ctx, s, http.MethodGet, path, nil)
}

func (s *Service) RollbackImport(ctx context.Context, id string) (video.ImportRollback, error) {
	if !video.ValidImportID(id) {
		return video.ImportRollback{}, &Error{Status: 404, Code: "import_not_found", Message: "This import was not found."}
	}
	return mutate[video.ImportRollback](ctx, s, http.MethodDelete, "imports/"+id, nil)
}
