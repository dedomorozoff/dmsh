package cli

import (
	"fmt"
	"os"
	"sort"
)

// dirEntries summarises the top of a directory for the system prompt. The
// model gets the file names up front, so "what is in this folder" and "which
// file defines X" do not start with a list_dir round trip.
func dirEntries(dir string, limit int) []string {
	if dir == "" || limit <= 0 {
		return nil
	}
	items, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(items))
	dirs, files := 0, 0
	for _, it := range items {
		if it.IsDir() {
			names = append(names, it.Name()+"/")
			dirs++
		} else {
			names = append(names, it.Name())
			files++
		}
	}
	sort.Strings(names)
	if len(names) > limit {
		rest := len(names) - limit
		names = append(names[:limit], fmt.Sprintf("(+%d more)", rest))
	}
	return append(names, fmt.Sprintf("[%d dirs, %d files]", dirs, files))
}
