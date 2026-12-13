package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
)

const runMainEnv = "SQL_EXPORT_TEST_RUN_MAIN"

// captureStdout runs f and returns what it wrote to os.Stdout.
func captureStdout(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("unable to create pipe: %v", err)
	}
	original := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = original }()

	done := make(chan string)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, r)
		done <- buf.String()
	}()
	f()
	_ = w.Close()
	return <-done
}

func TestMainShowsHelp(t *testing.T) {
	originalArgs := os.Args
	t.Cleanup(func() { os.Args = originalArgs })

	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "no arguments", args: []string{"sql-export"}, want: "SQL data exporter"},
		{name: "help flag", args: []string{"sql-export", "--help"}, want: "Available Commands"},
		{name: "screen help", args: []string{"sql-export", "screen", "--help"}, want: "--config"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			os.Args = tt.args
			out := captureStdout(t, main)
			if !strings.Contains(out, tt.want) {
				t.Errorf("output does not contain %q:\n%s", tt.want, out)
			}
		})
	}
}

// TestMainExitsOnError runs main in a child process, as it calls os.Exit on
// failure.
func TestMainExitsOnError(t *testing.T) {
	if os.Getenv(runMainEnv) != "" {
		os.Args = append([]string{"sql-export"}, strings.Fields(os.Getenv(runMainEnv))...)
		main()
		return
	}

	tests := []struct {
		name    string
		args    string
		wantErr string
	}{
		{name: "missing config", args: "screen", wantErr: "configuration file is not specified"},
		{name: "unknown command", args: "unknown", wantErr: `unknown command "unknown"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// #nosec G204 -- re-runs this test binary
			cmd := exec.Command(os.Args[0], "-test.run=^TestMainExitsOnError$")
			cmd.Env = append(os.Environ(), runMainEnv+"="+tt.args)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr

			err := cmd.Run()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) {
				t.Fatalf("expected the process to exit with an error, got %v", err)
			}
			if code := exitErr.ExitCode(); code != 1 {
				t.Errorf("expected exit code 1, got %d", code)
			}
			if !strings.Contains(stderr.String(), tt.wantErr) {
				t.Errorf("stderr does not contain %q:\n%s", tt.wantErr, stderr.String())
			}
		})
	}
}
