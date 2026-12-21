package catalog

import (
	"database/sql"
)

func nullStringPtr(value sql.NullString) *string {
	if value.Valid && value.String != "" {
		return &value.String
	}
	return nil
}

func durationPtr(ms int64) *uint64 {
	if ms <= 0 {
		return nil
	}
	value := uint64(ms)
	return &value
}
