package httpapi

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/aliwert/relay-forge/internal/events"
)

const (
	defaultPageSize = 20
	maxPageSize     = 100
)

var errInvalidLimit = errors.New("invalid limit")

func parsePagination(r *http.Request) (events.Cursor, int, error) {
	limit := defaultPageSize
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > maxPageSize {
			return events.Cursor{}, 0, errInvalidLimit
		}
		limit = parsed
	}

	cursor := events.Cursor{}
	if raw := r.URL.Query().Get("cursor"); raw != "" {
		decoded, err := events.DecodeCursor(raw)
		if err != nil {
			return events.Cursor{}, 0, err
		}
		cursor = decoded
	}
	return cursor, limit, nil
}
