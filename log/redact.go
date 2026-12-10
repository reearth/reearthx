package log

import "strings"

const dupKeyMarker = "dup key: {"

// RedactDuplicateKey cuts a MongoDB duplicate key error (E11000) at its key
// document, which echoes the value that collided, and keeps the collection
// and index name before it. The server writes the values unescaped, so the
// end of the document cannot be found: text after it is dropped too.
func RedactDuplicateKey(s string) string {
	i := strings.Index(s, dupKeyMarker)
	if i < 0 {
		return s
	}
	return s[:i] + "dup key: { <redacted> }"
}
