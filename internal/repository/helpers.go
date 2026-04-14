package repository

import "database/sql"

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
