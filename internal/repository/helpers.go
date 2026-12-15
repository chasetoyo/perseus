package repository

import (
	"database/sql"
	"strings"
)

func nullableTimeValue(val *sql.NullTime) any {
	if val == nil || !val.Valid {
		return nil
	}
	return val.Time
}

func nullableStringValue(val *sql.NullString) any {
	if val == nil || !val.Valid {
		return nil
	}
	return val.String
}

func nullableFloatValue(val *sql.NullFloat64) any {
	if val == nil || !val.Valid {
		return nil
	}
	return val.Float64
}

// prefixed qualifies every column in a comma-separated column list with a table
// alias, so a shared list like sessionColumns can be used in a join.
func prefixed(alias, columns string) string {
	parts := strings.Split(columns, ",")
	for i, p := range parts {
		parts[i] = alias + strings.TrimSpace(p)
	}
	return strings.Join(parts, ", ")
}
