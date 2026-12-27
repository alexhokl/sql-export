package model

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("failed to write temp config: %v", err)
	}
	return path
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name        string
		config      ExportConfig
		wantErr     bool
		errContains string
	}{
		{
			name:   "no columns",
			config: ExportConfig{Sheets: []SheetConfig{{Name: "users", Query: "SELECT 1"}}},
		},
		{
			name: "format without a data type",
			config: ExportConfig{Sheets: []SheetConfig{{
				Name:    "users",
				Columns: []ColumnConfig{{Index: 1, Format: "dd-MM-yyyy"}},
			}}},
		},
		{
			name: "valid data types",
			config: ExportConfig{Sheets: []SheetConfig{
				{
					Name:  "users",
					Query: "SELECT 1",
					Columns: []ColumnConfig{
						{Index: 5, DataType: "date", Format: "dd-MM-yyyy"},
						{Index: 6, DataType: "money"},
					},
				},
			}},
		},
		{
			name: "unsupported data type",
			config: ExportConfig{Sheets: []SheetConfig{
				{
					Name:  "users",
					Query: "SELECT 1",
					Columns: []ColumnConfig{
						{Index: 5, DataType: "number"},
					},
				},
			}},
			wantErr:     true,
			errContains: "unsupported data_type [number] on sheet [users] column index [5]",
		},
		{
			name: "error mentions failing sheet and column",
			config: ExportConfig{Sheets: []SheetConfig{
				{
					Name:    "valid",
					Query:   "SELECT 1",
					Columns: []ColumnConfig{{Index: 1, DataType: "date"}},
				},
				{
					Name:  "orders",
					Query: "SELECT 1",
					Columns: []ColumnConfig{
						{Index: 2, DataType: "money"},
						{Index: 3, DataType: "percent"},
					},
				},
			}},
			wantErr:     true,
			errContains: "unsupported data_type [percent] on sheet [orders] column index [3]",
		},
		{
			name:   "service account key with subject",
			config: ExportConfig{GoogleServiceAccountKeyFilePath: "key.json", GoogleSubject: "user@example.com"},
		},
		{
			name:   "application default credentials with subject",
			config: ExportConfig{GoogleUseApplicationDefaultCredentials: true, GoogleSubject: "user@example.com"},
		},
		{
			name:        "service account key and application default credentials",
			config:      ExportConfig{GoogleServiceAccountKeyFilePath: "key.json", GoogleUseApplicationDefaultCredentials: true},
			wantErr:     true,
			errContains: "cannot be used together",
		},
		{
			name:        "subject without service account",
			config:      ExportConfig{GoogleClientSecretFilePath: "secret.json", GoogleSubject: "user@example.com"},
			wantErr:     true,
			errContains: "google_subject requires",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				if !strings.Contains(err.Error(), tt.errContains) {
					t.Errorf("error %q does not contain %q", err.Error(), tt.errContains)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestParseConfig(t *testing.T) {
	t.Run("valid config", func(t *testing.T) {
		path := writeTempConfig(t, `
database_type: mssql
database:
  server: example.com
  port: 1433
  name: Northwind
  username: sa
  password: pass
document_name: Google.DocumentExport.Example
sheets:
  - name: users
    query: "SELECT TOP 10 * FROM Users"
    columns:
      - index: 5
        data_type: date
        format: dd-MM-yyyy
`)
		config, err := ParseConfig(path)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if config.DatabaseType != "mssql" {
			t.Errorf("expected database_type mssql, got %q", config.DatabaseType)
		}
		if len(config.Sheets) != 1 {
			t.Fatalf("expected 1 sheet, got %d", len(config.Sheets))
		}
		if config.Sheets[0].Columns[0].Format != "dd-MM-yyyy" {
			t.Errorf("expected format dd-MM-yyyy, got %q", config.Sheets[0].Columns[0].Format)
		}
	})

	t.Run("invalid column type rejected", func(t *testing.T) {
		path := writeTempConfig(t, `
database_type: mssql
sheets:
  - name: users
    query: "SELECT 1"
    columns:
      - index: 0
        data_type: number
`)
		_, err := ParseConfig(path)
		if err == nil {
			t.Fatal("expected error for unsupported data_type, got nil")
		}
		if !strings.Contains(err.Error(), "unsupported data_type [number]") {
			t.Errorf("unexpected error: %v", err)
		}
	})

	t.Run("missing file", func(t *testing.T) {
		_, err := ParseConfig(filepath.Join(t.TempDir(), "missing.yml"))
		if err == nil {
			t.Fatal("expected error for missing file, got nil")
		}
	})

	t.Run("malformed yaml", func(t *testing.T) {
		path := writeTempConfig(t, ":\n\tinvalid yaml content: [")
		_, err := ParseConfig(path)
		if err == nil {
			t.Fatal("expected error for malformed yaml, got nil")
		}
	})

	t.Run("duplicate keys rejected by yaml v3", func(t *testing.T) {
		path := writeTempConfig(t, `
database_type: mssql
database_type: postgres
`)
		_, err := ParseConfig(path)
		if err == nil {
			t.Fatal("expected error for duplicate keys, got nil")
		}
	})
}

func TestGoogleAuthMethod(t *testing.T) {
	tests := []struct {
		name   string
		config ExportConfig
		want   GoogleAuthMethod
	}{
		{name: "client secret", config: ExportConfig{GoogleClientSecretFilePath: "secret.json"}, want: GoogleAuthUser},
		{name: "nothing configured", config: ExportConfig{}, want: GoogleAuthUser},
		{name: "service account key", config: ExportConfig{GoogleClientSecretFilePath: "secret.json", GoogleServiceAccountKeyFilePath: "key.json"}, want: GoogleAuthServiceAccountKey},
		{name: "application default credentials", config: ExportConfig{GoogleUseApplicationDefaultCredentials: true}, want: GoogleAuthApplicationDefault},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.config.GoogleAuthMethod(); got != tt.want {
				t.Errorf("GoogleAuthMethod() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestColumnConfigAccessors(t *testing.T) {
	tests := []struct {
		name   string
		column ColumnConfig
	}{
		{name: "date column", column: ColumnConfig{Index: 3, DataType: "date", Format: "yyyy-MM-dd"}},
		{name: "money column without format", column: ColumnConfig{Index: 0, DataType: "money"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.column.ColumnIndex(); got != tt.column.Index {
				t.Errorf("ColumnIndex() = %d, want %d", got, tt.column.Index)
			}
			if got := tt.column.ColumnDataType(); got != tt.column.DataType {
				t.Errorf("ColumnDataType() = %q, want %q", got, tt.column.DataType)
			}
			if got := tt.column.ColumnFormat(); got != tt.column.Format {
				t.Errorf("ColumnFormat() = %q, want %q", got, tt.column.Format)
			}
		})
	}
}
