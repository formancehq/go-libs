package service

import (
	"errors"
	"fmt"
	"strconv"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	errorsutils "github.com/formancehq/go-libs/v5/pkg/errors"
)

func TestBindEnvBeforeRunRejectsMalformedSelectedEnvironment(t *testing.T) {
	t.Setenv("GRPC_PORT", "not-an-integer")

	runCalled := false
	persistentPreRunCalled := false
	preRunCalled := false
	root := &cobra.Command{Use: "service"}
	root.PersistentPreRun = func(*cobra.Command, []string) {
		persistentPreRunCalled = true
	}
	run := &cobra.Command{
		Use: "run",
		PreRun: func(*cobra.Command, []string) {
			preRunCalled = true
		},
		Run: func(*cobra.Command, []string) {
			runCalled = true
		},
	}
	run.Flags().Int("grpc-port", 8888, "")
	root.AddCommand(run)
	root.SetArgs([]string{"run"})
	root.SilenceUsage = true
	root.SilenceErrors = true

	bindEnvForExecute(root)
	err := root.Execute()
	require.Error(t, err)
	require.ErrorContains(t, err, "GRPC_PORT")
	require.ErrorContains(t, err, "--grpc-port")
	require.False(t, runCalled)
	require.False(t, persistentPreRunCalled)
	require.False(t, preRunCalled)
}

func TestBindEnvBeforeRunPreservesExplicitFlagPrecedence(t *testing.T) {
	t.Setenv("GRPC_PORT", "not-an-integer")

	var effectivePort int
	root := &cobra.Command{Use: "service"}
	run := &cobra.Command{
		Use: "run",
		RunE: func(cmd *cobra.Command, _ []string) error {
			var err error
			effectivePort, err = cmd.Flags().GetInt("grpc-port")

			return err
		},
	}
	run.Flags().Int("grpc-port", 8888, "")
	root.AddCommand(run)
	root.SetArgs([]string{"run", "--grpc-port", "9999"})

	bindEnvForExecute(root)
	require.NoError(t, root.Execute())
	require.Equal(t, 9999, effectivePort)
}

func TestBindEnvBeforeRunSlicePrecedence(t *testing.T) {
	for _, test := range []struct {
		name        string
		args        []string
		wantStrings []string
		wantInts    []int
		wantArray   []string
	}{
		{name: "environment only", args: []string{"run"}, wantStrings: []string{"env-one", "env-two"}, wantInts: []int{7, 8}, wantArray: []string{"env-array"}},
		{name: "matching first CLI still appends later CLI", args: []string{"run", "--names=env-one,env-two", "--names=cli-three", "--numbers=7,8", "--numbers=9", "--labels=env-array", "--labels=cli-array"}, wantStrings: []string{"env-one", "env-two", "cli-three"}, wantInts: []int{7, 8, 9}, wantArray: []string{"env-array", "cli-array"}},
		{name: "first CLI overrides", args: []string{"run", "--names=cli one", "--numbers=1,2", "--labels=cli-array"}, wantStrings: []string{"cli one"}, wantInts: []int{1, 2}, wantArray: []string{"cli-array"}},
		{name: "repeated CLI appends", args: []string{"run", "--names=cli one", "--names=cli two", "--numbers=1,2", "--numbers=3", "--labels=cli-array", "--labels=second-array"}, wantStrings: []string{"cli one", "cli two"}, wantInts: []int{1, 2, 3}, wantArray: []string{"cli-array", "second-array"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("NAMES", "env-one,env-two")
			t.Setenv("NUMBERS", "7,8")
			t.Setenv("LABELS", "env-array")
			root := &cobra.Command{Use: "service"}
			run := &cobra.Command{Use: "run", RunE: func(cmd *cobra.Command, _ []string) error {
				strings, err := cmd.Flags().GetStringSlice("names")
				require.NoError(t, err)
				ints, err := cmd.Flags().GetIntSlice("numbers")
				require.NoError(t, err)
				require.Equal(t, test.wantStrings, strings)
				require.Equal(t, test.wantInts, ints)
				array, err := cmd.Flags().GetStringArray("labels")
				require.NoError(t, err)
				require.Equal(t, test.wantArray, array)
				return nil
			}}
			run.Flags().StringSlice("names", nil, "")
			run.Flags().IntSlice("numbers", nil, "")
			run.Flags().StringArray("labels", nil, "")
			root.AddCommand(run)
			root.SetArgs(test.args)
			bindEnvForExecute(root)
			require.NoError(t, root.Execute())
		})
	}
}

func TestBindEnvBeforeRunIPNetSlicePrecedence(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
		want []string
	}{
		{name: "environment only", args: []string{"run"}, want: []string{"10.0.0.0/8"}},
		{name: "first CLI overrides", args: []string{"run", "--cidrs=192.168.0.0/16"}, want: []string{"192.168.0.0/16"}},
		{name: "repeated CLI appends", args: []string{"run", "--cidrs=192.168.0.0/16", "--cidrs=172.16.0.0/12"}, want: []string{"192.168.0.0/16", "172.16.0.0/12"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("CIDRS", "10.0.0.0/8")
			root := &cobra.Command{Use: "service"}
			run := &cobra.Command{Use: "run", RunE: func(cmd *cobra.Command, _ []string) error {
				cidrs, err := cmd.Flags().GetIPNetSlice("cidrs")
				if err != nil {
					return err
				}
				got := make([]string, 0, len(cidrs))
				for _, cidr := range cidrs {
					got = append(got, cidr.String())
				}
				require.Equal(t, test.want, got)
				return nil
			}}
			run.Flags().IPNetSlice("cidrs", nil, "")
			root.AddCommand(run)
			root.SetArgs(test.args)
			bindEnvForExecute(root)
			require.NoError(t, root.Execute())
		})
	}
}

func TestBindEnvBeforeRunIPNetSliceRejectsSelectedInvalidEnvironment(t *testing.T) {
	t.Setenv("CIDRS", "invalid-cidr")
	root := &cobra.Command{Use: "service", SilenceErrors: true, SilenceUsage: true}
	runCalled := false
	run := &cobra.Command{Use: "run", Run: func(*cobra.Command, []string) { runCalled = true }}
	run.Flags().IPNetSlice("cidrs", nil, "")
	root.AddCommand(run)
	root.SetArgs([]string{"run"})
	bindEnvForExecute(root)
	require.ErrorContains(t, root.Execute(), "CIDRS")
	require.False(t, runCalled)
}

func TestBindEnvForExecuteBindsValidEnvironmentBeforeExecution(t *testing.T) {
	t.Setenv("GRPC_PORT", "9999")

	root := &cobra.Command{Use: "service"}
	run := &cobra.Command{Use: "run", Run: func(*cobra.Command, []string) {}}
	run.Flags().Int("grpc-port", 8888, "")
	root.AddCommand(run)

	bindEnvForExecute(root)
	port, err := run.Flags().GetInt("grpc-port")
	require.NoError(t, err)
	require.Equal(t, 9999, port)
}

func TestBindEnvBeforeRunIgnoresMalformedEnvironmentForUnselectedCommand(t *testing.T) {
	t.Setenv("GRPC_PORT", "not-an-integer")

	root := &cobra.Command{Use: "service"}
	run := &cobra.Command{Use: "run", Run: func(*cobra.Command, []string) {}}
	run.Flags().Int("grpc-port", 8888, "")
	versionCalled := false
	version := &cobra.Command{
		Use: "version",
		Run: func(*cobra.Command, []string) {
			versionCalled = true
		},
	}
	root.AddCommand(run, version)
	root.SetArgs([]string{"version"})

	bindEnvForExecute(root)
	require.NoError(t, root.Execute())
	require.True(t, versionCalled)
}

func TestExecuteExitCode(t *testing.T) {
	require.Equal(t, 1, exitCode(errors.New("plain failure")))
	require.Equal(t, 78, exitCode(fmt.Errorf("start: %w", errorsutils.NewErrorWithExitCode(errors.New("bad config"), 78))))
	require.Equal(t, 3, exitCode(errorsutils.ErrorWithExitCode{Err: errors.New("value form"), ExitCode: 3}))
}

func TestEnvironmentBindingErrorDebugMode(t *testing.T) {
	for _, mode := range []string{"absent", "enabled", "disabled", "environment-only"} {
		for _, binder := range []string{"execute", "command", "flag-set"} {
			t.Run(mode+"/"+binder, func(t *testing.T) {
				t.Setenv("GRPC_PORT", "sensitive-invalid-port")
				t.Setenv("DEBUG", "true")
				root := &cobra.Command{Use: "service", SilenceErrors: true, SilenceUsage: true}
				run := &cobra.Command{Use: "run", Run: func(*cobra.Command, []string) {
					t.Fatal("malformed environment must be rejected before run")
				}}
				run.Flags().Int("grpc-port", 8888, "")
				root.AddCommand(run)
				args := []string{"run"}
				if mode != "absent" {
					root.PersistentFlags().Bool(DebugFlag, mode == "disabled", "")
				}
				switch mode {
				case "enabled":
					args = append(args, "--debug")
				case "disabled":
					args = append(args, "--debug=false")
				}
				var err error
				if binder == "execute" {
					root.SetArgs(args)
					bindEnvForExecute(root)
					err = root.Execute()
				} else {
					require.NoError(t, run.ParseFlags(args[1:]))
					if binder == "command" {
						err = BindEnvToCommandWithError(root)
					} else {
						err = BindEnvToFlagSetWithError(run.Flags())
					}
				}
				require.Error(t, err)
				var binding *EnvironmentBindingError
				require.ErrorAs(t, err, &binding)
				require.ErrorIs(t, err, strconv.ErrSyntax)
				require.ErrorContains(t, err, "GRPC_PORT")
				require.ErrorContains(t, err, "--grpc-port")
				for _, formatted := range []string{err.Error(), fmt.Sprintf("%+v", err)} {
					if mode == "enabled" {
						require.Contains(t, formatted, binding.Unwrap().Error())
						require.Contains(t, formatted, "sensitive-invalid-port")
					} else {
						require.NotContains(t, formatted, "sensitive-invalid-port")
					}
				}
			})
		}
	}
}
