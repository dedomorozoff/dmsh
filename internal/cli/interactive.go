package cli

import (
	"fmt"

	tea "charm.land/bubbletea/v2"
	"github.com/spf13/cobra"
)

func runInteractive(cmd *cobra.Command, rf *rootFlags) error {
	out := cmd.OutOrStdout()
	errOut := cmd.ErrOrStderr()

	fmt.Fprintln(out, "╔══════════════════════════════════════════╗")
	fmt.Fprintln(out, "║      dmsh — Direct Model Shell           ║")
	fmt.Fprintln(out, "║   Type commands in natural language      ║")
	fmt.Fprintln(out, "║   Example: show me all files             ║")
	fmt.Fprintln(out, "║   /help for commands, /audit for log     ║")
	fmt.Fprintln(out, "║   --preview adds a review step           ║")
	fmt.Fprintln(out, "╚══════════════════════════════════════════╝")
	fmt.Fprintln(out, "")

	s, err := newSession(rf.cfg)
	if err != nil {
		fmt.Fprintf(errOut, "%sModel error: %v%s\n", colorRed, err, colorReset)
		fmt.Fprintln(errOut, "Run: dmsh model")
		fmt.Fprintln(errOut, "")
		return err
	}
	defer s.close()
	if err := s.setupDebug(rf.debug, rf.debugFile); err != nil {
		fmt.Fprintf(errOut, "%sDebug log: %v%s\n", colorYellow, err, colorReset)
	}
	s.setSessionName(rf.sessionName)
	s.setAutoYes(rf.autoYes)
	s.printNotice(errOut)

	m := NewTuiModel(rf, s)
	tm, ok := m.(tuiModel)
	if !ok {
		return fmt.Errorf("unexpected TUI model %T", m)
	}
	// The approver lives in the session (tool loop), the modal lives in the
	// program. A shared holder bridges them after the program is created.
	holder := &sendHolder{}
	tm.send = holder
	s.approver = &tuiApprover{send: holder}
	p := tea.NewProgram(tm)
	holder.fn = p.Send
	_, err = p.Run()
	if errOut != nil && err != nil {
		fmt.Fprintf(errOut, "%s%s\n", colorRed, err)
	}
	return err
}
