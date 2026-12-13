package command

import (
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	"github.com/alexhokl/helper/database"
	"github.com/alexhokl/sql-export/model"
)

func TestSortedReplacementKeys(t *testing.T) {
	tests := []struct {
		name         string
		replacements map[string]string
		expected     []string
	}{
		{
			name:         "empty map",
			replacements: map[string]string{},
			expected:     []string{},
		},
		{
			name: "longest key first",
			replacements: map[string]string{
				"id":      "1",
				"user_id": "2",
			},
			expected: []string{"user_id", "id"},
		},
		{
			name: "same length keys lexicographic",
			replacements: map[string]string{
				"beta":  "b",
				"alpha": "a",
			},
			expected: []string{"alpha", "beta"},
		},
		{
			name: "mixed lengths and ties",
			replacements: map[string]string{
				"b":       "1",
				"a":       "2",
				"cc":      "3",
				"user_id": "4",
				"aa":      "5",
				"order":   "6",
			},
			expected: []string{"user_id", "order", "aa", "cc", "a", "b"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			keys := sortedKeys(tt.replacements)
			if len(keys) != len(tt.expected) {
				t.Fatalf("expected %d keys, got %d", len(tt.expected), len(keys))
			}
			for i, k := range keys {
				if k != tt.expected[i] {
					t.Errorf("position %d: expected %q, got %q", i, tt.expected[i], k)
				}
			}
		})
	}
}

func TestGetDatabaseConnection(t *testing.T) {
	tests := []struct {
		name         string
		databaseType string
		wantErr      string
	}{
		{name: "mssql", databaseType: "mssql"},
		{name: "postgres", databaseType: "postgres"},
		{name: "unsupported type", databaseType: "oracle", wantErr: "un-supported database type [oracle]"},
		{name: "empty type", databaseType: "", wantErr: "un-supported database type []"},
		{name: "type is case sensitive", databaseType: "MSSQL", wantErr: "un-supported database type [MSSQL]"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := &model.ExportConfig{
				DatabaseType: tt.databaseType,
				Database: database.Config{
					Server:   "127.0.0.1",
					Port:     closedLocalPort(t),
					Username: "user",
					Password: "pass",
					Name:     "db",
				},
			}
			// sql.Open does not connect, so no database is contacted here.
			conn, err := getDatabaseConnection(config)
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("error %q does not contain %q", err.Error(), tt.wantErr)
				}
				if conn != nil {
					t.Errorf("expected nil connection on error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if conn == nil {
				t.Fatal("expected a connection, got nil")
			}
			if err := conn.Close(); err != nil {
				t.Errorf("unable to close connection: %v", err)
			}
		})
	}
}

// cellValues dereferences the *interface{} cells returned by database.GetData.
func cellValues(t *testing.T, row []interface{}) []interface{} {
	t.Helper()
	values := make([]interface{}, len(row))
	for i, cell := range row {
		p, ok := cell.(*interface{})
		if !ok {
			t.Fatalf("cell %d has type %T, expected *interface{}", i, cell)
		}
		values[i] = *p
	}
	return values
}

func TestGetData(t *testing.T) {
	errQuery := errors.New("relation does not exist")
	errRows := errors.New("connection reset while reading rows")

	tests := []struct {
		name         string
		sheets       []model.SheetConfig
		replacements map[string]string
		results      map[string]fakeResult
		wantQueries  []string
		wantErr      error
		wantData     []database.TableData // cells compared after dereferencing
	}{
		{
			name:        "no sheets",
			sheets:      nil,
			wantQueries: nil,
			wantData:    []database.TableData{},
		},
		{
			name:   "single sheet without replacements",
			sheets: []model.SheetConfig{{Name: "users", Query: "SELECT id, name FROM users"}},
			results: map[string]fakeResult{
				"SELECT id, name FROM users": {
					columns: []string{"id", "name"},
					rows:    [][]driver.Value{{int64(1), "alice"}, {int64(2), nil}},
				},
			},
			wantQueries: []string{"SELECT id, name FROM users"},
			wantData: []database.TableData{
				{
					Columns: []string{"id", "name"},
					Rows:    [][]interface{}{{int64(1), "alice"}, {int64(2), nil}},
				},
			},
		},
		{
			name:   "longer key replaced before the key it contains",
			sheets: []model.SheetConfig{{Name: "orders", Query: "SELECT * FROM orders WHERE customer = user_id AND order_no = id"}},
			replacements: map[string]string{
				"id":      "7",
				"user_id": "42",
			},
			results: map[string]fakeResult{
				"SELECT * FROM orders WHERE customer = 42 AND order_no = 7": {
					columns: []string{"total"},
					rows:    [][]driver.Value{{int64(100)}},
				},
			},
			wantQueries: []string{"SELECT * FROM orders WHERE customer = 42 AND order_no = 7"},
			wantData: []database.TableData{
				{Columns: []string{"total"}, Rows: [][]interface{}{{int64(100)}}},
			},
		},
		{
			name: "every occurrence replaced in every sheet, sheets kept in order",
			sheets: []model.SheetConfig{
				{Name: "a", Query: "SELECT {{from}}, {{from}}"},
				{Name: "b", Query: "SELECT {{to}}"},
			},
			replacements: map[string]string{
				"{{from}}": "'2024-01-01'",
				"{{to}}":   "'2024-12-31'",
			},
			results: map[string]fakeResult{
				"SELECT '2024-01-01', '2024-01-01'": {columns: []string{"x", "y"}},
				"SELECT '2024-12-31'": {
					columns: []string{"z"},
					rows:    [][]driver.Value{{"done"}},
				},
			},
			wantQueries: []string{"SELECT '2024-01-01', '2024-01-01'", "SELECT '2024-12-31'"},
			wantData: []database.TableData{
				{Columns: []string{"x", "y"}},
				{Columns: []string{"z"}, Rows: [][]interface{}{{"done"}}},
			},
		},
		{
			name: "query error stops at the failing sheet",
			sheets: []model.SheetConfig{
				{Name: "a", Query: "SELECT bad"},
				{Name: "b", Query: "SELECT never"},
			},
			results:     map[string]fakeResult{"SELECT bad": {err: errQuery}},
			wantQueries: []string{"SELECT bad"},
			wantErr:     errQuery,
		},
		{
			name:   "row iteration error",
			sheets: []model.SheetConfig{{Name: "a", Query: "SELECT 1"}},
			results: map[string]fakeResult{
				"SELECT 1": {
					columns: []string{"n"},
					rows:    [][]driver.Value{{int64(1)}},
					rowsErr: errRows,
				},
			},
			wantQueries: []string{"SELECT 1"},
			wantErr:     errRows,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, connector := newFakeDB(t, tt.results)

			dataList, err := getData(db, tt.sheets, tt.replacements)

			queries := connector.recordedQueries()
			if len(queries) != len(tt.wantQueries) {
				t.Fatalf("expected queries %q, got %q", tt.wantQueries, queries)
			}
			for i := range queries {
				if queries[i] != tt.wantQueries[i] {
					t.Errorf("query %d: expected %q, got %q", i, tt.wantQueries[i], queries[i])
				}
			}

			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("expected error %v, got %v", tt.wantErr, err)
				}
				if dataList != nil {
					t.Errorf("expected nil data on error, got %v", dataList)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if dataList == nil {
				t.Fatal("expected non-nil data list")
			}
			if len(dataList) != len(tt.wantData) {
				t.Fatalf("expected %d tables, got %d", len(tt.wantData), len(dataList))
			}
			for i, want := range tt.wantData {
				got := dataList[i]
				if strings.Join(got.Columns, ",") != strings.Join(want.Columns, ",") {
					t.Errorf("table %d: expected columns %q, got %q", i, want.Columns, got.Columns)
				}
				if len(got.Rows) != len(want.Rows) {
					t.Fatalf("table %d: expected %d rows, got %d", i, len(want.Rows), len(got.Rows))
				}
				for r, wantRow := range want.Rows {
					gotRow := cellValues(t, got.Rows[r])
					if len(gotRow) != len(wantRow) {
						t.Fatalf("table %d row %d: expected %d cells, got %d", i, r, len(wantRow), len(gotRow))
					}
					for c := range wantRow {
						if gotRow[c] != wantRow[c] {
							t.Errorf("table %d row %d cell %d: expected %#v, got %#v", i, r, c, wantRow[c], gotRow[c])
						}
					}
				}
			}
		})
	}
}
