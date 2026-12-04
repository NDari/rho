package main

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/NDari/rho/core/config"
	"github.com/NDari/rho/core/docs"
	"github.com/NDari/rho/core/manual"
	"github.com/NDari/rho/tui"
)

// cliIntro opens the Overview page printed by rho docs.
const cliIntro = "These pages are also inside Rho: `/docs` opens them in the TUI and the GUI, with search. " +
	"`rho docs PAGE` prints a page, and `rho docs TOPIC` the section about a command or setting, such as `rho docs tree` or `rho docs bash.timeout`."

// docsManual builds the manual for the current directory, without
// starting extensions.
func docsManual() (manual.Manual, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return manual.Manual{}, err
	}
	p, err := config.ResolvePaths(cwd)
	if err != nil {
		return manual.Manual{}, err
	}
	f := tui.DocsFrontend()
	f.Name, f.Intro = "CLI", cliIntro
	return manual.Build(manual.FromPaths(p, f)), nil
}

func newDocsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "docs [page, topic or file]",
		Short: "Print Rho's docs and examples",
		Long: "Print Rho's docs and examples. With no argument, list them.\n" +
			"A topic prints the section about a command or setting (rho docs tree). Some pages describe Rho as configured\n" +
			"in the current directory. The guides are also installed under the Rho home (shown in the list), so a model can\n" +
			"read and search them, and /docs shows every page inside Rho.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			man, err := docsManual()
			if err != nil {
				return err
			}
			if len(args) == 1 {
				if t, ok := man.Find(args[0]); ok {
					_, err := fmt.Fprint(out, manual.Section(man.Pages[t.Page].Body, t))
					return err
				}
				data, err := docs.Read(args[0])
				if err != nil {
					return fmt.Errorf("no page, topic or file %q; run rho docs to list them", args[0])
				}
				_, err = out.Write(data)
				return err
			}
			fmt.Fprintln(out, "Pages (rho docs <page>):")
			for _, p := range man.Pages {
				fmt.Fprintf(out, "  %-16s %s\n", p.Name, p.Summary)
			}
			fmt.Fprintln(out, "\nA topic prints one section: rho docs tree, rho docs bash.timeout.")
			fmt.Fprintln(out, "\nExamples (rho docs <file>):")
			for _, e := range docs.Examples() {
				fmt.Fprintf(out, "  %s\n", e)
			}
			if home, err := config.HomeDir(); err == nil {
				if dir, err := docs.Install(home); err == nil {
					fmt.Fprintf(out, "\nInstalled copy: %s\n", dir)
				}
			}
			return nil
		},
	}
}
