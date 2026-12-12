package store

import (
	"context"
	"database/sql"
	"slices"

	"iglo/internal/video"
)

func attachArtwork(ctx context.Context, tx *sql.Tx, items []video.Item, version *int64) error {
	parents, err := artworkParents(ctx, tx, items, version)
	if err != nil {
		return err
	}
	for i := range items {
		item := &items[i]
		item.Artwork = parents.effectiveArtwork(*item)
		item.Revision = video.Revision("ir", item)
	}
	return nil
}

type ArtworkJob struct {
	ItemID, LibraryID string
	Kind, Content     string
}

// ArtworkJobs returns one batch of artwork references for background warming.
func (s *Store) ArtworkJobs(ctx context.Context, after string) ([]ArtworkJob, string, error) {
	var jobs []ArtworkJob
	next := ""
	err := s.read(ctx, func(tx *sql.Tx) error {
		var items []video.Item
		err := eachRow(ctx, tx, `
			SELECT i.id,i.library_id,i.data FROM items i JOIN libraries l ON l.id=i.library_id
			WHERE i.active AND i.id>? AND l.configured AND l.state='ok' ORDER BY i.id LIMIT 64
		`, []any{after}, func(rows *sql.Rows) error {
			var id, library, data string
			if err := rows.Scan(&id, &library, &data); err != nil {
				return dbError(err)
			}
			var item video.Item
			if err := decode(data, &item); err != nil {
				return err
			}
			item.ID, item.LibraryID = id, library
			items = append(items, item)
			next = id
			return nil
		})
		if err != nil || len(items) == 0 {
			return err
		}
		parents, err := artworkParents(ctx, tx, items, nil)
		if err != nil {
			return err
		}
		for _, item := range items {
			for _, art := range item.Artwork {
				jobs = append(jobs, ArtworkJob{item.ID, item.LibraryID, art.Kind, art.Revision})
			}
			if source := parents.inheritedPrimary(item); source.itemID != "" {
				jobs = append(jobs, ArtworkJob{item.ID, item.LibraryID, "primary", source.art.Revision})
			}
		}
		return nil
	})
	return jobs, next, err
}

type artworkAncestors map[string]video.Item

func (parents artworkAncestors) effectiveArtwork(item video.Item) []video.Artwork {
	source := parents.inheritedPrimary(item)
	if source.itemID == "" {
		return item.Artwork
	}
	return slices.Insert(item.Artwork, 0, video.Artwork{
		Kind: "primary", Revision: source.revision(source.art.Revision), InheritedFrom: source.itemKind,
	})
}

// Read each ancestor once per page, using the same snapshot as its children.
func artworkParents(ctx context.Context, tx *sql.Tx, items []video.Item, version *int64) (artworkAncestors, error) {
	var ids []string
	seen := map[string]bool{}
	for _, item := range items {
		if !needsPrimary(item) {
			continue
		}
		for _, id := range []string{item.Numbering.SeriesID, item.Numbering.SeasonID} {
			if id != "" && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	parents := artworkAncestors{}
	if len(ids) == 0 {
		return parents, nil
	}
	err := eachRow(ctx, tx, `
		SELECT i.id,i.library_id,COALESCE(h.data,i.data)
		FROM json_each(?1) ids JOIN items i ON i.id=ids.value
		LEFT JOIN item_history h ON h.item_id=i.id AND h.version=(
			SELECT min(version) FROM item_history WHERE item_id=i.id AND version>?2
		)
		WHERE (i.active OR ?2 IS NOT NULL) AND i.kind IN ('series','season')
	`, []any{encode(ids), version}, func(rows *sql.Rows) error {
		var id, library, data string
		if err := rows.Scan(&id, &library, &data); err != nil {
			return dbError(err)
		}
		var item video.Item
		if err := decode(data, &item); err != nil {
			return err
		}
		item.LibraryID = library
		parents[id] = item
		return nil
	})
	return parents, err
}

func needsPrimary(item video.Item) bool {
	return item.Numbering != nil && (item.Kind == video.SeasonItem || item.Kind == video.EpisodeItem) &&
		primaryArtwork(item).Kind == ""
}

func primaryArtwork(item video.Item) video.Artwork {
	for _, art := range item.Artwork {
		if art.Kind == "primary" {
			return art
		}
	}
	return video.Artwork{}
}

func ownArtwork(item video.Item, kind string) video.Artwork {
	for _, art := range item.Artwork {
		if art.Kind == kind && art.InheritedFrom == "" && !art.Generated {
			return art
		}
	}
	return video.Artwork{}
}

type artworkSource struct {
	itemID   string
	itemKind video.ItemKind
	art      video.Artwork
}

// ArtworkRevisions distinguishes the public artwork version from its bytes.
type ArtworkRevisions struct {
	Advertised string
	Content    string
}

func (s artworkSource) revisions(content string) ArtworkRevisions {
	return ArtworkRevisions{Advertised: s.revision(content), Content: content}
}

func (s artworkSource) revision(content string) string {
	if s.itemKind == "" {
		return content
	}
	return video.Revision("ar", [3]string{s.itemID, s.art.Kind, content})
}

func (parents artworkAncestors) inheritedPrimary(item video.Item) artworkSource {
	if !needsPrimary(item) {
		return artworkSource{}
	}
	series := parents[item.Numbering.SeriesID]
	if series.Kind != video.SeriesItem || series.LibraryID != item.LibraryID {
		return artworkSource{}
	}
	if item.Kind == video.EpisodeItem {
		if art := ownArtwork(series, "backdrop"); art.Kind != "" {
			return artworkSource{series.ID, series.Kind, art}
		}
		season := parents[item.Numbering.SeasonID]
		if season.Kind == video.SeasonItem && season.LibraryID == item.LibraryID &&
			season.Numbering != nil && season.Numbering.SeriesID == series.ID {
			if art := ownArtwork(season, "primary"); art.Kind != "" {
				return artworkSource{season.ID, season.Kind, art}
			}
		}
	}
	if art := ownArtwork(series, "primary"); art.Kind != "" {
		return artworkSource{series.ID, series.Kind, art}
	}
	return artworkSource{}
}
