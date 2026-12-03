// Command covergate fails when total statement coverage is below a floor. It
// reads the profile written by `go test -coverprofile` so CI does not depend on
// awk, grep or a particular shell.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

func main() {
	profile := flag.String("profile", "cover.out", "coverage profile written by go test -coverprofile")
	min := flag.Float64("min", 65, "minimum total statement coverage, percent")
	flag.Parse()

	f, err := os.Open(*profile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "covergate:", err)
		os.Exit(2)
	}
	defer func() { _ = f.Close() }()

	total, covered, err := sumProfile(f)
	if err != nil {
		fmt.Fprintln(os.Stderr, "covergate:", err)
		os.Exit(2)
	}
	if total == 0 {
		fmt.Fprintln(os.Stderr, "covergate: profile has no statements")
		os.Exit(2)
	}
	pct := 100 * float64(covered) / float64(total)
	fmt.Printf("total coverage: %.1f%% (%d/%d statements), minimum %.1f%%\n", pct, covered, total, *min)
	if pct+1e-9 < *min {
		os.Exit(1)
	}
}

// sumProfile returns statement and covered-statement counts. Lines look like
//
//	github.com/x/y/file.go:12.2,15.3 4 1
//
// where the last field is the execution count. The "mode:" header is skipped.
func sumProfile(r io.Reader) (total, covered int, err error) {
	sc := bufio.NewScanner(r)
	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "mode:") {
			continue
		}
		fields := strings.Fields(text)
		if len(fields) != 3 {
			return 0, 0, fmt.Errorf("line %d: expected 3 fields, got %d", line, len(fields))
		}
		stmts, perr := strconv.Atoi(fields[1])
		if perr != nil {
			return 0, 0, fmt.Errorf("line %d: bad statement count %q", line, fields[1])
		}
		count, perr := strconv.Atoi(fields[2])
		if perr != nil {
			return 0, 0, fmt.Errorf("line %d: bad execution count %q", line, fields[2])
		}
		total += stmts
		if count > 0 {
			covered += stmts
		}
	}
	if err := sc.Err(); err != nil {
		return 0, 0, err
	}
	return total, covered, nil
}
