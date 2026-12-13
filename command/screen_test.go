package command

import (
	"fmt"
	"strings"
	"testing"

	"github.com/alexhokl/helper/database"
	"github.com/alexhokl/sql-export/model"
)

func TestRunScreen(t *testing.T) {
	tests := []struct {
		name    string
		config  func(t *testing.T) *model.ExportConfig
		wantErr string
	}{
		{
			name: "unsupported database type",
			config: func(t *testing.T) *model.ExportConfig {
				return &model.ExportConfig{DatabaseType: "mysql"}
			},
			wantErr: "un-supported database type [mysql]",
		},
		{
			name: "postgres unreachable",
			config: func(t *testing.T) *model.ExportConfig {
				return &model.ExportConfig{
					DatabaseType: "postgres",
					Database: database.Config{
						Server:   fmt.Sprintf("127.0.0.1:%d", closedLocalPort(t)),
						Username: "user",
						Password: "pass",
						Name:     "db",
					},
					Sheets: []model.SheetConfig{{Name: "s", Query: "SELECT 1"}},
				}
			},
			wantErr: "connect",
		},
		{
			name: "mssql unreachable",
			config: func(t *testing.T) *model.ExportConfig {
				return &model.ExportConfig{
					DatabaseType: "mssql",
					Database: database.Config{
						Server:   "127.0.0.1",
						Port:     closedLocalPort(t),
						Username: "user",
						Password: "pass",
						Name:     "db",
					},
					Sheets: []model.SheetConfig{{Name: "s", Query: "SELECT 1"}},
				}
			},
			wantErr: "connect",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := runScreen(tt.config(t), nil)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error %q does not contain %q", err.Error(), tt.wantErr)
			}
		})
	}
}
