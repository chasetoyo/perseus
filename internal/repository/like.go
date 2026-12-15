package repository

import "strings"

// likeEscaper neutralises the three characters that mean something inside a
// LIKE or ILIKE pattern. Postgres treats backslash as the escape character by default.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// containsPattern builds an ILIKE pattern matching s as literal text anywhere in
// a column. Without escaping, a search for "%" matches every row and "100%"
// matches "100 anything", so the user's text would act as a pattern, not a search term.
func containsPattern(s string) string {
	return "%" + likeEscaper.Replace(s) + "%"
}
