// backuper: a retro terminal backup tool for Linux and WSL.
//
//	backuper                    interactive TUI
//	backuper run --auto         run all ready, auto-enabled jobs (what the schedule calls)
//	backuper run <job>          run one job now, non-interactively
//	backuper list               show jobs
//	backuper schedule [hourly|daily|weekly|off|status]
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/local/backuper/internal/config"
	"github.com/local/backuper/internal/engine"
	"github.com/local/backuper/internal/schedule"
	"github.com/local/backuper/internal/tui"
)

var version = "0.1.0"

func usage() {
	fmt.Fprint(os.Stderr, `backuper - retro backup TUI

usage:
  backuper                              open the interactive UI
  backuper run --auto                   run every ready + auto job (used by the schedule)
  backuper run <job>                    run one job now without the UI (after its first interactive run)
  backuper list                         list jobs
  backuper schedule hourly|daily|weekly install/replace the background schedule
  backuper schedule off                 remove it
  backuper schedule status              show it
  backuper version
`)
}

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		if err := tui.Run(version); err != nil {
			fmt.Fprintln(os.Stderr, "backuper:", err)
			os.Exit(1)
		}
		return
	}
	switch args[0] {
	case "run":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		only := ""
		if len(args) > 1 && args[1] != "--auto" {
			only = args[1]
			cfg, err := config.Load()
			if err != nil || cfg.Job(only) == nil {
				fmt.Fprintf(os.Stderr, "backuper: no job named %q\n", only)
				os.Exit(2)
			}
		}
		if n := engine.RunAuto(ctx, only, os.Stdout); n > 0 {
			os.Exit(1)
		}
	case "list", "ls":
		cfg, err := config.Load()
		if err != nil {
			fmt.Fprintln(os.Stderr, "backuper:", err)
			os.Exit(1)
		}
		for _, j := range cfg.Jobs {
			state := "ready"
			if !j.Ready {
				state = "needs first interactive run"
			}
			fmt.Printf("%-16s %-8s auto=%-5v %-28s %s -> %s\n", j.Name, j.Mode, j.Auto, state, j.Source, j.TargetLabel)
		}
	case "schedule":
		sub := "status"
		if len(args) > 1 {
			sub = args[1]
		}
		switch sub {
		case "status":
			st := schedule.Get()
			fmt.Printf("backend=%s installed=%v frequency=%s next=%s\n", st.Backend, st.Installed, st.Frequency, st.Next)
		case "off", "remove":
			if err := schedule.Remove(); err != nil {
				fmt.Fprintln(os.Stderr, "backuper:", err)
				os.Exit(1)
			}
			fmt.Println("schedule removed")
		case "hourly", "daily", "weekly":
			exe, err := schedule.InstallBinary()
			if err == nil {
				var msg string
				msg, err = schedule.Install(exe, sub)
				fmt.Println(msg, "->", exe)
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, "backuper:", err)
				os.Exit(1)
			}
		default:
			usage()
			os.Exit(2)
		}
	case "version", "--version", "-v":
		fmt.Println("backuper", version)
	default:
		usage()
		os.Exit(2)
	}
}
