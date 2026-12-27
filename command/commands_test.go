package command

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("unable to write config: %v", err)
	}
	return path
}

func TestNewManagerCli(t *testing.T) {
	if NewManagerCli() == nil {
		t.Fatal("expected a ManagerCli, got nil")
	}
}

func TestNewManagerCommandStructure(t *testing.T) {
	cmd := NewManagerCommand(NewManagerCli())
	if cmd.Use != "sql-export" {
		t.Errorf("expected Use sql-export, got %q", cmd.Use)
	}
	if !cmd.SilenceUsage {
		t.Error("expected SilenceUsage to be set")
	}

	for _, name := range []string{"screen", "gsheets"} {
		t.Run(name, func(t *testing.T) {
			sub, _, err := cmd.Find([]string{name})
			if err != nil {
				t.Fatalf("subcommand %s not found: %v", name, err)
			}
			if sub.Name() != name {
				t.Fatalf("expected subcommand %s, got %s", name, sub.Name())
			}
			for _, flag := range []struct{ name, shorthand string }{{"config", "c"}, {"replace", "r"}} {
				f := sub.Flags().Lookup(flag.name)
				if f == nil {
					t.Errorf("flag --%s missing", flag.name)
					continue
				}
				if f.Shorthand != flag.shorthand {
					t.Errorf("flag --%s: expected shorthand %q, got %q", flag.name, flag.shorthand, f.Shorthand)
				}
			}
		})
	}
}

// TestManagerCommandExecute runs the command tree as the binary does. Each
// case builds a new tree, so no flag value or Changed state carries over.
func TestManagerCommandExecute(t *testing.T) {
	invalidColumnConfig := `
database_type: mssql
sheets:
  - name: users
    query: "SELECT 1"
    columns:
      - index: 0
        data_type: number
`
	unsupportedDatabaseConfig := `
database_type: oracle
sheets:
  - name: users
    query: "SELECT 1"
`
	unreachablePostgresConfig := func(t *testing.T) string {
		return fmt.Sprintf(`
database_type: postgres
database:
  server: "127.0.0.1:%d"
  username: user
  password: pass
  name: db
sheets:
  - name: users
    query: "SELECT * FROM users WHERE id = {id}"
`, closedLocalPort(t))
	}

	tests := []struct {
		name string
		// args returns the command line; it may create config files.
		args       func(t *testing.T) []string
		wantErr    string
		wantErrIs  error
		wantOutput string
	}{
		{
			name:       "no subcommand shows help",
			args:       func(t *testing.T) []string { return nil },
			wantOutput: "SQL data exporter",
		},
		{
			name:       "screen with arguments shows help",
			args:       func(t *testing.T) []string { return []string{"screen", "extra"} },
			wantOutput: "Export data on-screen",
		},
		{
			name:       "gsheets with arguments shows help",
			args:       func(t *testing.T) []string { return []string{"gsheets", "extra"} },
			wantOutput: "Export data onto a Google Sheets",
		},
		{
			name:    "screen without config",
			args:    func(t *testing.T) []string { return []string{"screen"} },
			wantErr: "configuration file is not specified",
		},
		{
			name:    "gsheets without config",
			args:    func(t *testing.T) []string { return []string{"gsheets"} },
			wantErr: "configuration file is not specified",
		},
		{
			name: "screen with missing config file",
			args: func(t *testing.T) []string {
				return []string{"screen", "--config", filepath.Join(t.TempDir(), "missing.yml")}
			},
			wantErrIs: os.ErrNotExist,
		},
		{
			name: "screen with invalid config",
			args: func(t *testing.T) []string {
				return []string{"screen", "-c", writeTempConfig(t, invalidColumnConfig)}
			},
			wantErr: "unsupported data_type [number]",
		},
		{
			name: "gsheets with invalid config",
			args: func(t *testing.T) []string {
				return []string{"gsheets", "-c", writeTempConfig(t, invalidColumnConfig)}
			},
			wantErr: "unsupported data_type [number]",
		},
		{
			name: "screen with malformed replacement",
			args: func(t *testing.T) []string {
				return []string{"screen", "-c", writeTempConfig(t, unsupportedDatabaseConfig), "-r", "novalue"}
			},
			wantErr: `invalid replacement "novalue"`,
		},
		{
			name: "gsheets with duplicated replacement",
			args: func(t *testing.T) []string {
				return []string{"gsheets", "-c", writeTempConfig(t, unsupportedDatabaseConfig), "-r", "a:1", "--replace", "a:2"}
			},
			wantErr: `duplicated replacement key "a"`,
		},
		{
			name: "screen with unsupported database",
			args: func(t *testing.T) []string {
				return []string{"screen", "-c", writeTempConfig(t, unsupportedDatabaseConfig)}
			},
			wantErr: "un-supported database type [oracle]",
		},
		{
			name: "gsheets with unsupported database",
			args: func(t *testing.T) []string {
				return []string{"gsheets", "-c", writeTempConfig(t, unsupportedDatabaseConfig)}
			},
			wantErr: "un-supported database type [oracle]",
		},
		{
			name: "screen with unreachable database",
			args: func(t *testing.T) []string {
				return []string{"screen", "-c", writeTempConfig(t, unreachablePostgresConfig(t)), "-r", "{id}:1"}
			},
			wantErr: "connect",
		},
		{
			name: "gsheets with unreachable database",
			args: func(t *testing.T) []string {
				return []string{"gsheets", "-c", writeTempConfig(t, unreachablePostgresConfig(t)), "-r", "{id}:1"}
			},
			wantErr: "connect",
		},
		{
			name:    "unknown flag",
			args:    func(t *testing.T) []string { return []string{"screen", "--unknown"} },
			wantErr: "unknown flag: --unknown",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := NewManagerCommand(NewManagerCli())
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			args := tt.args(t)
			if args == nil {
				args = []string{}
			}
			cmd.SetArgs(args)

			err := cmd.Execute()
			if tt.wantErrIs != nil {
				if !errors.Is(err, tt.wantErrIs) {
					t.Errorf("expected %v, got %v", tt.wantErrIs, err)
				}
				return
			}
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("error %q does not contain %q", err.Error(), tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !strings.Contains(out.String(), tt.wantOutput) {
				t.Errorf("output does not contain %q:\n%s", tt.wantOutput, out.String())
			}
		})
	}
}
