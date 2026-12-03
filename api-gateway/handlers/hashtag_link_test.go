package handlers

import (
	"context"
	"database/sql"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/pratamaWahyuadi/mokibox/shared/db"
)

type orderRecordingStore struct{ upserts []string }

func (s *orderRecordingStore) UpsertHashtag(_ context.Context, name string) (db.Hashtag, error) {
	s.upserts = append(s.upserts, name)
	return db.Hashtag{ID: uuid.New(), Name: name}, nil
}

func (s *orderRecordingStore) InsertVideoHashtag(context.Context, db.InsertVideoHashtagParams) error {
	return nil
}

// Tags must be upserted in sorted order regardless of caption
// order, so concurrent confirms lock new tag rows consistently.
func TestLinkVideoHashtagsUpsertsInSortedOrder(t *testing.T) {
	for _, desc := range []string{"#b #c #a", "#a #b #c", "#c #a #b"} {
		s := &orderRecordingStore{}
		err := linkVideoHashtags(context.Background(), s, uuid.New(), sql.NullString{String: desc, Valid: true})
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"a", "b", "c"}; !slices.Equal(s.upserts, want) {
			t.Fatalf("%q: upsert order = %v, want %v", desc, s.upserts, want)
		}
	}
}
