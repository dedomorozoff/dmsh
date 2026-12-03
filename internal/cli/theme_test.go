package cli

import (
	"testing"
)

func TestStyleEnabledHonoursEnvironment(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("DMSH_PLAIN", "")
	t.Setenv("TERM", "xterm-256color")
	if !styleEnabled() {
		t.Fatal("styling must be on for a normal terminal")
	}

	t.Setenv("NO_COLOR", "1")
	if styleEnabled() {
		t.Fatal("NO_COLOR must disable styling")
	}

	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "dumb")
	if styleEnabled() {
		t.Fatal("TERM=dumb must disable styling")
	}

	t.Setenv("TERM", "xterm")
	t.Setenv("DMSH_PLAIN", "1")
	if styleEnabled() {
		t.Fatal("DMSH_PLAIN=1 must disable styling")
	}
}

func TestPlainModeKeepsColorsEmpty(t *testing.T) {
	// The palette is initialized once per process; the fallback itself must be
	// a no-op, which is what pipes and NO_COLOR users depend on.
	if paint("\x1b[31m") != "" && !styleOn {
		t.Fatal("paint must return nothing when styling is off")
	}
	if styleOn && paint("\x1b[31m") != "\x1b[31m" {
		t.Fatal("paint must keep the code when styling is on")
	}
}
