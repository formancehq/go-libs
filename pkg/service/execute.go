package service

import (
	"os"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	errorsutils "github.com/formancehq/go-libs/v5/pkg/errors"
)

// Execute runs cmd and exits the process when it fails: with the exit code
// the error carries (see errors.NewErrorWithExitCode), 1 otherwise. App.Run
// returns both kinds of exit-coded failure with the code in the chain: a
// start failure as ErrStartFailed wrapping its cause and the code the
// constructor or hook attached, and a shutdown exit code as
// ErrShutdownExitCode. One lookup therefore covers both, and an error without
// a code needs no wrapping to exit 1. For slice flags, the first explicit CLI
// occurrence replaces an environment value; later CLI occurrences append.
func Execute(cmd *cobra.Command) {
	bindEnvForExecute(cmd)
	if err := cmd.Execute(); err != nil {
		os.Exit(exitCode(err))
	}
}

func exitCode(err error) int {
	if code, ok := errorsutils.ExitCodeFromError(err); ok {
		return code
	}

	return 1
}

// bindEnvForExecute binds environment values early so Cobra initializers can
// observe valid values, except IPNetSlice values, which pflag cannot replace
// after binding. Those are bound after CLI parsing. Parse failures are deferred
// until argument validation, after Cobra has marked explicit CLI flags Changed. A
// malformed environment value therefore fails only when no higher-precedence
// CLI value replaced it, and always before pre-run or run hooks start service
// components.
func bindEnvForExecute(cmd *cobra.Command) {
	bindingErrors := make(map[*pflag.Flag]error)
	bindEnvToCommandWithDeferredErrors(cmd, bindingErrors)
	rejectSelectedEnvErrorsBeforeRun(cmd, bindingErrors)
}

func bindEnvToCommandWithDeferredErrors(cmd *cobra.Command, bindingErrors map[*pflag.Flag]error) {
	bindEnvToFlagSetWithDeferredErrors(cmd.Flags(), bindingErrors)
	bindEnvToFlagSetWithDeferredErrors(cmd.PersistentFlags(), bindingErrors)

	for _, subCmd := range cmd.Commands() {
		bindEnvToCommandWithDeferredErrors(subCmd, bindingErrors)
	}
}

func bindEnvToFlagSetWithDeferredErrors(set *pflag.FlagSet, bindingErrors map[*pflag.Flag]error) {
	set.VisitAll(func(flag *pflag.Flag) {
		if flag.Changed {
			return
		}
		if _, alreadyBound := bindingErrors[flag]; alreadyBound {
			return
		}
		if flag.Value.Type() == "ipNetSlice" {
			return
		}
		if err := bindEnvToFlag(set, flag); err != nil {
			bindingErrors[flag] = err
			return
		}
		if flag.Changed {
			if slice, ok := flag.Value.(pflag.SliceValue); ok {
				flag.Value = &cliPrecedenceSliceValue{Value: flag.Value, SliceValue: slice, fromEnvironment: true}
			}
		}
	})
}

// cliPrecedenceSliceValue discards an environment-bound slice on the first CLI
// occurrence. Later CLI occurrences retain pflag's normal append behavior.
type cliPrecedenceSliceValue struct {
	pflag.Value
	pflag.SliceValue
	fromEnvironment bool
}

func (v *cliPrecedenceSliceValue) Set(value string) error {
	if !v.fromEnvironment {
		return v.Value.Set(value)
	}
	if err := v.Replace(nil); err != nil {
		return err
	}
	v.fromEnvironment = false
	return v.Value.Set(value)
}

func rejectSelectedEnvErrorsBeforeRun(cmd *cobra.Command, bindingErrors map[*pflag.Flag]error) {
	originalArgs := cmd.Args
	cmd.Args = func(cmd *cobra.Command, args []string) error {
		var selectedError error
		cmd.Flags().VisitAll(func(flag *pflag.Flag) {
			if selectedError != nil || flag.Changed {
				return
			}
			selectedError = bindingErrors[flag]
			if selectedError == nil && flag.Value.Type() == "ipNetSlice" {
				selectedError = bindEnvToFlag(cmd.Flags(), flag)
			}
		})
		if selectedError != nil {
			return environmentBindingErrorForCommand(selectedError, cmd)
		}
		if originalArgs != nil {
			return originalArgs(cmd, args)
		}

		return nil
	}

	for _, subCmd := range cmd.Commands() {
		rejectSelectedEnvErrorsBeforeRun(subCmd, bindingErrors)
	}
}
