package archive

import (
	"testing"
	"time"
)

func TestSortDate(t *testing.T) {
	date := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
	internal := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	fallback := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct{ date, internal, want time.Time }{
		"date wins":         {date, internal, date},
		"date only":         {date, time.Time{}, date},
		"internal":          {time.Time{}, internal, internal},
		"fallback":          {time.Time{}, time.Time{}, fallback},
		"unix epoch is set": {time.Unix(0, 0), internal, time.Unix(0, 0)},
	} {
		if got := SortDate(tc.date, tc.internal, fallback); !got.Equal(tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

func TestSortDateYearBoundary(t *testing.T) {
	zero := time.Time{}
	for name, tc := range map[string]struct {
		date string
		year int
	}{
		"evening west of UTC is next year": {"2025-12-31T23:30:00-05:00", 2026},
		"night east of UTC is last year":   {"2026-01-01T00:30:00+02:00", 2025},
		"mid year":                         {"2025-06-15T12:00:00+09:00", 2025},
	} {
		d, err := time.Parse(time.RFC3339, tc.date)
		if err != nil {
			t.Fatal(err)
		}
		if got := SortDate(d, zero, zero).UTC().Year(); got != tc.year {
			t.Errorf("%s: year %d, want %d", name, got, tc.year)
		}
	}
}
