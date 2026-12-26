package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	opts, err := parseArgs(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gumcp: %v\n", err)
		fmt.Fprintln(os.Stderr, "Try 'gumcp --help' for more information.")
		return 1
	}
	if opts.ShowHelp {
		fmt.Print(helpText)
		return 0
	}
	if opts.ShowVersion {
		fmt.Printf("gumcp %s\n", version)
		return 0
	}
	if opts.StateDir == "" {
		opts.StateDir = defaultStateDir()
	}
	store := newStateStore(opts.StateDir)
	result := &Result{}

	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(signalCtx)
	defer cancel()

	useTUI := !opts.NoProgress && term.IsTerminal(os.Stderr.Fd())
	if useTUI {
		events := make(chan event, 1024)
		emit := func(ev event) {
			// Progress ticks are coalesced: if the UI is busy, dropping a
			// sample is harmless because later events carry absolute totals.
			if _, ok := ev.(copyProgressEvent); ok {
				select {
				case events <- ev:
				default:
				}
				return
			}
			events <- ev
		}

		engineDone := make(chan struct{})
		go func() {
			defer close(engineDone)
			engineRun(ctx, opts, store, result, emit)
			close(events)
		}()

		model := newUIModel(cancel, events)
		programOpts := []tea.ProgramOption{
			tea.WithOutput(os.Stderr),
		}
		if term.IsTerminal(os.Stdin.Fd()) {
			programOpts = append(programOpts, tea.WithInput(os.Stdin))
		} else {
			programOpts = append(programOpts, tea.WithInput(nil))
		}
		program := tea.NewProgram(model, programOpts...)
		if _, runErr := program.Run(); runErr != nil &&
			!errors.Is(runErr, tea.ErrInterrupted) &&
			!errors.Is(runErr, tea.ErrProgramKilled) {
			fmt.Fprintf(os.Stderr, "gumcp: %v\n", runErr)
		}

		// Ensure the engine has stopped and the event channel is drained even
		// if Bubble Tea exited early (for example on SIGTERM).
		cancel()
		for range events {
		}
		<-engineDone
	} else {
		engineRun(ctx, opts, store, result, func(ev event) {
			if v, ok := ev.(verboseEvent); ok && opts.Verbose {
				fmt.Fprintln(os.Stderr, v.Line)
			}
		})
	}

	for _, warning := range result.Warnings {
		fmt.Fprintf(os.Stderr, "gumcp: warning: %v\n", warning)
	}
	for _, copyErr := range result.Errors {
		fmt.Fprintf(os.Stderr, "gumcp: %v\n", copyErr)
	}
	if result.Cancelled {
		return 130
	}
	if len(result.Errors) > 0 {
		return 1
	}
	return 0
}
