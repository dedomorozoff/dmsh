package main

import (
	"strings"
	"testing"
)

func TestSumProfile(t *testing.T) {
	profile := strings.Join([]string{
		"mode: set",
		"example.com/a/a.go:1.1,2.2 4 1",
		"example.com/a/a.go:4.1,6.2 3 0",
		"example.com/b/b.go:1.1,2.2 5 2",
		"",
	}, "\n")
	total, covered, err := sumProfile(strings.NewReader(profile))
	if err != nil {
		t.Fatalf("sumProfile: %v", err)
	}
	if total != 12 || covered != 9 {
		t.Fatalf("total=%d covered=%d, want 12/9", total, covered)
	}
}

func TestSumProfileRejectsBrokenLines(t *testing.T) {
	for _, profile := range []string{
		"mode: set\nexample.com/a.go:1.1,2.2 4\n",
		"mode: set\nexample.com/a.go:1.1,2.2 x 1\n",
		"mode: set\nexample.com/a.go:1.1,2.2 4 y\n",
	} {
		if _, _, err := sumProfile(strings.NewReader(profile)); err == nil {
			t.Fatalf("profile %q must be rejected", profile)
		}
	}
}

func TestSumProfileEmpty(t *testing.T) {
	total, covered, err := sumProfile(strings.NewReader("mode: set\n"))
	if err != nil || total != 0 || covered != 0 {
		t.Fatalf("empty profile = %d/%d, %v", total, covered, err)
	}
}
