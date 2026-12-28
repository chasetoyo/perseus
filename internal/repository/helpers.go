package repository

import "strings"

// prefixed qualifies every column in a comma-separated column list with a table
// alias, so a shared list like sessionColumns can be used in a join.
func prefixed(alias, columns string) string {
	parts := strings.Split(columns, ",")
	for i, p := range parts {
		parts[i] = alias + strings.TrimSpace(p)
	}
	return strings.Join(parts, ", ")
}
