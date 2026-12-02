package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/dedomorozoff/dmsh/internal/rag"
)

// ragContext returns top-k project-doc chunks relevant to query, file:line
// first. It is best-effort: any error yields empty context and the prompt
// proceeds without docs. Content is untrusted.
func (s *session) ragContext(query string, k int) string {
	if strings.TrimSpace(query) == "" {
		return ""
	}
	st := s.docStore()
	if st == nil {
		return ""
	}
	hits, err := st.Search(query, k)
	if err != nil || len(hits) == 0 {
		return ""
	}
	var b strings.Builder
	for _, h := range hits {
		fmt.Fprintf(&b, "%s:%d\n", h.File, h.Line)
		lines := strings.Split(h.Text, "\n")
		if len(lines) > 3 {
			lines = lines[:3]
		}
		for _, line := range lines {
			fmt.Fprintf(&b, "  %s\n", line)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func (s *session) docStore() *rag.Store {
	s.mu.Lock()
	if s.ragStore != nil {
		st := s.ragStore
		s.mu.Unlock()
		return st
	}
	s.mu.Unlock()

	cwd, _ := os.Getwd()
	st, _, err := openDocStore(cwd)
	if err != nil {
		return nil
	}
	s.mu.Lock()
	if s.ragStore == nil {
		s.ragStore = st
	} else {
		st.Close()
		st = s.ragStore
	}
	s.mu.Unlock()
	return st
}
