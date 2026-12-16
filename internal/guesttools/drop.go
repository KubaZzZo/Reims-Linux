package guesttools

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Drop is the bounded JSON line preceding a single raw file on a dedicated SSH channel.
type Drop struct {
	Name   string
	Size   int64
	SHA256 string
}

func (d Drop) Valid() bool {
	return d.Size >= 0 && d.Size <= 1<<30 && len(d.SHA256) == 64 &&
		len(d.Name) > 0 && len(d.Name) <= 255 && utf8.ValidString(d.Name) &&
		!strings.HasPrefix(d.Name, ".") && !strings.ContainsAny(d.Name, "/\\") &&
		strings.IndexFunc(d.Name, unicode.IsControl) < 0
}
