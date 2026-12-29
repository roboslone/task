package main

import (
	"context"
	stderrors "errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/spf13/pflag"

	"github.com/go-task/task/v3"
	"github.com/go-task/task/v3/args"
	"github.com/go-task/task/v3/errors"
	"github.com/go-task/task/v3/experiments"
	"github.com/go-task/task/v3/internal/complete"
	"github.com/go-task/task/v3/internal/filepathext"
	"github.com/go-task/task/v3/internal/flags"
	"github.com/go-task/task/v3/internal/logger"
	"github.com/go-task/task/v3/internal/term"
	"github.com/go-task/task/v3/internal/version"
	"github.com/go-task/task/v3/taskfile/ast"
)

func main() {
	if err := run(); err != nil {
		if stderrors.Is(err, task.ErrInterrupted) {
			os.Exit(130)
		}
		l := &logger.Logger{
			Stdout:  os.Stdout,
			Stderr:  os.Stderr,
			Verbose: flags.Verbose,
			Color:   flags.Color,
		}
		if err, ok := err.(*errors.TaskRunError); ok && flags.ExitCode {
			emitCIErrorAnnotation(err)
			l.Errf(logger.Red, "%v\n", err)
			os.Exit(err.TaskExitCode())
		}
		if err, ok := err.(errors.TaskError); ok {
			emitCIErrorAnnotation(err)
			l.Errf(logger.Red, "%v\n", err)
			os.Exit(err.Code())
		}
		emitCIErrorAnnotation(err)
		l.Errf(logger.Red, "%v\n", err)
		os.Exit(errors.CodeUnknown)
	}
	os.Exit(errors.CodeOk)
}

// emitCIErrorAnnotation emits an error annotation for supported CI providers.
func emitCIErrorAnnotation(err error) {
	if isGA, _ := strconv.ParseBool(os.Getenv("GITHUB_ACTIONS")); !isGA {
		return
	}
	if e, ok := err.(*errors.TaskRunError); ok {
		fmt.Fprintf(os.Stdout, "::error title=Task '%s' failed::%v\n", e.TaskName, e.Err)
		return
	}
	fmt.Fprintf(os.Stdout, "::error title=Task failed::%v\n", err)
}

func run() error {
	// Dispatched before flag validation: the args after __complete are the
	// user's command line, not Task's own flags.
	if complete.IsActive() {
		return runComplete(complete.Words())
	}

	log := &logger.Logger{
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		Verbose: flags.Verbose,
		Color:   flags.Color,
	}

	if err := flags.Validate(); err != nil {
		return err
	}

	if err := experiments.Validate(); err != nil {
		log.Warnf("%s\n", err.Error())
	}

	if flags.Version {
		fmt.Println(version.GetVersionWithBuildInfo())
		return nil
	}

	if flags.Help {
		pflag.Usage()
		return nil
	}

	if flags.Experiments {
		return log.PrintExperiments()
	}

	if flags.Init {
		wd, err := os.Getwd()
		if err != nil {
			return err
		}
		args, _, err := args.Get()
		if err != nil {
			return err
		}
		path := wd
		if len(args) > 0 {
			name := args[0]
			if filepathext.IsExtOnly(name) {
				name = filepathext.SmartJoin(filepath.Dir(name), "Taskfile"+filepath.Ext(name))
			}
			path = filepathext.SmartJoin(wd, name)
		}
		finalPath, err := task.InitTaskfile(path)
		if err != nil {
			return err
		}
		if !flags.Silent {
			if flags.Verbose {
				log.Outf(logger.Default, "%s\n", task.DefaultTaskfile)
			}
			log.Outf(logger.Green, "Taskfile created: %s\n", filepathext.TryAbsToRel(finalPath))
		}
		return nil
	}

	if flags.Completion != "" {
		script, err := task.Completion(flags.Completion)
		if err != nil {
			return err
		}
		fmt.Println(script)
		return nil
	}

	e := task.NewExecutor(
		flags.WithFlags(),
		task.WithVersionCheck(true),
	)
	if err := e.Setup(); err != nil {
		return err
	}

	if flags.ClearCache {
		cachePath := filepath.Join(e.TempDir.Remote, "remote")
		return os.RemoveAll(cachePath)
	}

	listOptions := task.NewListOptions(
		flags.List,
		flags.ListAll,
		flags.ListJson,
		flags.NoStatus,
		flags.Nested,
	)
	if listOptions.ShouldListTasks() {
		if flags.Silent {
			return e.ListTaskNames(flags.ListAll)
		}
		foundTasks, err := e.ListTasks(listOptions)
		if err != nil {
			return err
		}
		if !foundTasks {
			os.Exit(errors.CodeUnknown)
		}
		return nil
	}

	// Parse the remaining arguments
	cliArgsPreDash, cliArgsPostDash, err := args.Get()
	if err != nil {
		return err
	}
	calls, globals := args.Parse(cliArgsPreDash...)

	// If there are no calls, run the default task instead
	if len(calls) == 0 {
		calls = append(calls, &task.Call{Task: "default"})
	}

	// Merge CLI variables first (e.g. FOO=bar) so they take priority over Taskfile defaults
	e.Taskfile.Vars.Merge(globals, nil)

	// Then ReverseMerge special variables so they're available for templating
	cliArgsPostDashQuoted, err := args.ToQuotedString(cliArgsPostDash)
	if err != nil {
		return err
	}
	specialVars := ast.NewVars()
	specialVars.Set("CLI_ARGS", ast.Var{Value: cliArgsPostDashQuoted})
	specialVars.Set("CLI_ARGS_LIST", ast.Var{Value: cliArgsPostDash})
	specialVars.Set("CLI_FORCE", ast.Var{Value: flags.Force || flags.ForceAll})
	specialVars.Set("CLI_SILENT", ast.Var{Value: flags.Silent})
	specialVars.Set("CLI_VERBOSE", ast.Var{Value: flags.Verbose})
	specialVars.Set("CLI_OFFLINE", ast.Var{Value: flags.Offline})
	specialVars.Set("CLI_ASSUME_YES", ast.Var{Value: flags.AssumeYes})
	e.Taskfile.Vars.ReverseMerge(specialVars, nil)
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(context.Canceled)

	// The TUI is opt-in and only for interactive terminals. An explicit --ui rich
	// without a TTY is an error; an implicit config request falls back to
	// normal output. --ui plain forces normal output.
	ui, err := resolveRenderUI(flags.UI, e.Taskfile.Render, os.Getenv("TASK_RENDER"))
	if err != nil {
		return err
	}
	tuiEnabled := false
	if ui == "rich" && !flags.Dry && !flags.Summary && !flags.Status && !listOptions.ShouldListTasks() {
		tuiEnabled = true
		if !term.IsTerminal() {
			if flags.UI != nil {
				return fmt.Errorf("task: --ui rich requires an interactive terminal (stdin and stdout must be TTYs)")
			}
			tuiEnabled = false
		} else if e.CanPrompt() {
			fmt.Fprintf(os.Stderr, "task: interactive prompts are active; using normal output instead of the TUI\n")
			tuiEnabled = false
		} else if interactive := e.InteractiveTasks(calls); len(interactive) > 0 {
			fmt.Fprintf(os.Stderr, "task: interactive task(s) %s found; using normal output instead of the TUI\n", strings.Join(interactive, ", "))
			tuiEnabled = false
		}
	}

	var session *tuiSession
	var runErr error
	if tuiEnabled {
		session, err = startTUISession(e, e.Concurrency, !flags.Color)
		if err != nil {
			return err
		}
		// finish needs the original run error, not the interrupt sentinel
		// returned to main.
		defer func() { session.finish(runErr) }()
		session.runner.SetInterruptHandler(func() {
			e.InterruptTUI()
			cancel(task.ErrInterrupted)
		})

		// SIGTERM/SIGHUP should cancel the run and restore the terminal, not
		// leave the TUI owning the terminal. (Ctrl-C is handled by the TUI as
		// a key event so it can cancel through the same context.)
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
		go func() {
			<-sigCh
			e.InterruptTUI()
			cancel(task.ErrInterrupted)
		}()
	} else if !flags.Watch {
		e.InterceptInterruptSignals(cancel)
	}

	if flags.Status {
		return e.Status(ctx, calls...)
	}

	runErr = e.Run(ctx, calls...)
	if stderrors.Is(context.Cause(ctx), task.ErrInterrupted) {
		return task.ErrInterrupted
	}
	return runErr
}

// resolveRenderUI decides the renderer. A nil --ui means it was not set, so
// TASK_RENDER wins over the Taskfile render setting; if neither asks for rich,
// the fallback is plain. An explicit --ui wins over both.
func resolveRenderUI(cliUI *string, taskfileRender, envRender string) (string, error) {
	if cliUI == nil {
		render := envRender
		if render == "" {
			render = taskfileRender
		}
		if render == "tui" {
			return "rich", nil
		}
		return "plain", nil
	}
	switch *cliUI {
	case "plain":
		return "plain", nil
	case "rich":
		return "rich", nil
	default:
		return "", fmt.Errorf("task: --ui must be plain or rich (got %q)", *cliUI)
	}
}
