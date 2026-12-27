package plugin

import "strings"

// EscapedComma replaces the commas of the credentials used in a list, so they don't split it.
// Neither configurations nor environment variables can have this character otherwise.
const EscapedComma = "\x00"

// SplitList returns the items of a comma separated list, without the empty ones.
func SplitList(list string) []string {
	var items []string
	for _, item := range strings.Split(list, ",") {
		if item = strings.TrimSpace(item); item != "" {
			items = append(items, strings.ReplaceAll(item, EscapedComma, ","))
		}
	}
	return items
}
