package command

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/alexhokl/helper/cli"
	"github.com/alexhokl/helper/database"
	"github.com/alexhokl/sql-export/model"
)

const (
	fakeTokenURL       = "https://oauth2.fake.test/token"
	fakeAccessToken    = "fake-access-token"
	fakeSpreadsheetID  = "fake-spreadsheet-id"
	fakeSpreadsheetURL = "https://docs.fake.test/spreadsheets/d/fake-spreadsheet-id"
	fakeAddedSheetID   = 101
)

var (
	testKeyOnce sync.Once
	testKeyPEM  []byte
	errTestKey  error
)

// serviceAccountKeyJSON returns a service account key generated for the test
// whose token endpoint is fakeTokenURL, so no real Google account is used.
func serviceAccountKeyJSON(t *testing.T) []byte {
	t.Helper()
	testKeyOnce.Do(func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			errTestKey = err
			return
		}
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			errTestKey = err
			return
		}
		testKeyPEM = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	})
	if errTestKey != nil {
		t.Fatalf("unable to generate test key: %v", errTestKey)
	}
	keyJSON, err := json.Marshal(map[string]string{
		"type":           "service_account",
		"project_id":     "fake-project",
		"private_key_id": "fake-key-id",
		"private_key":    string(testKeyPEM),
		"client_email":   "exporter@fake-project.iam.gserviceaccount.com",
		"client_id":      "1234567890",
		"token_uri":      fakeTokenURL,
	})
	if err != nil {
		t.Fatalf("unable to marshal key: %v", err)
	}
	return keyJSON
}

func writeTempFile(t *testing.T, name string, content []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("unable to write %s: %v", path, err)
	}
	return path
}

type recordedRequest struct {
	method string
	host   string
	path   string
	body   string
	auth   string
}

// fakeGoogle is an http.RoundTripper standing in for the Google token
// endpoint and the Sheets API. Any other host fails the test, so nothing
// leaves the process.
type fakeGoogle struct {
	t        *testing.T
	failAt   int  // 1-based number of the Sheets API call answered with HTTP 500
	tokenErr bool // answer token requests with HTTP 400

	mu       sync.Mutex
	requests []recordedRequest
	apiCalls int
}

func (f *fakeGoogle) context() context.Context {
	return context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: f})
}

func (f *fakeGoogle) recorded() []recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedRequest(nil), f.requests...)
}

func (f *fakeGoogle) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		b, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		_ = req.Body.Close()
		body = b
	}
	f.mu.Lock()
	f.requests = append(f.requests, recordedRequest{
		method: req.Method,
		host:   req.URL.Host,
		path:   req.URL.Path,
		body:   string(body),
		auth:   req.Header.Get("Authorization"),
	})
	if req.URL.Host == "sheets.googleapis.com" {
		f.apiCalls++
	}
	apiCall := f.apiCalls
	f.mu.Unlock()

	respond := func(status int, payload string) (*http.Response, error) {
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(payload)),
			Request:    req,
		}, nil
	}

	if req.URL.String() == fakeTokenURL {
		if f.tokenErr {
			return respond(http.StatusBadRequest, `{"error":"invalid_grant","error_description":"fake rejection"}`)
		}
		return respond(http.StatusOK, fmt.Sprintf(`{"access_token":%q,"token_type":"Bearer","expires_in":3600}`, fakeAccessToken))
	}
	if req.URL.Host != "sheets.googleapis.com" {
		f.t.Errorf("unexpected request to %s", req.URL)
		return nil, fmt.Errorf("fakeGoogle: unexpected host %s", req.URL.Host)
	}
	if f.failAt != 0 && apiCall == f.failAt {
		return respond(http.StatusInternalServerError, `{"error":{"code":500,"message":"fake failure","status":"INTERNAL"}}`)
	}

	switch {
	case req.Method == http.MethodPost && req.URL.Path == "/v4/spreadsheets":
		return respond(http.StatusOK, fmt.Sprintf(`{"spreadsheetId":%q,"spreadsheetUrl":%q}`, fakeSpreadsheetID, fakeSpreadsheetURL))
	case req.Method == http.MethodPost && req.URL.Path == "/v4/spreadsheets/"+fakeSpreadsheetID+":batchUpdate":
		if strings.Contains(string(body), `"addSheet"`) {
			return respond(http.StatusOK, fmt.Sprintf(`{"replies":[{"addSheet":{"properties":{"sheetId":%d}}}]}`, fakeAddedSheetID))
		}
		return respond(http.StatusOK, `{"replies":[{}]}`)
	case req.Method == http.MethodPut && strings.HasPrefix(req.URL.Path, "/v4/spreadsheets/"+fakeSpreadsheetID+"/values/"):
		return respond(http.StatusOK, `{}`)
	}
	f.t.Errorf("unexpected Sheets API request %s %s", req.Method, req.URL)
	return respond(http.StatusNotFound, `{"error":{"code":404,"message":"not found"}}`)
}

// fakeOpenCommand puts a stand-in for the browser opener (open or xdg-open)
// first on PATH and returns the file it writes its arguments to. With
// present=false, PATH holds no opener at all.
func fakeOpenCommand(t *testing.T, present bool) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake browser opener is a shell script")
	}
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "open-args")
	if present {
		name, _ := cli.GetOpenCommand()
		script := fmt.Sprintf("#!/bin/sh\necho \"$@\" > %q\n", argsFile)
		// #nosec G306 -- the stand-in must be executable
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o700); err != nil {
			t.Fatalf("unable to write fake opener: %v", err)
		}
	}
	t.Setenv("PATH", dir)
	return argsFile
}

// jwtClaims decodes the claims of the JWT assertion in a token request body.
func jwtClaims(t *testing.T, body string) map[string]interface{} {
	t.Helper()
	form, err := url.ParseQuery(body)
	if err != nil {
		t.Fatalf("unable to parse token request %q: %v", body, err)
	}
	parts := strings.Split(form.Get("assertion"), ".")
	if len(parts) != 3 {
		t.Fatalf("expected a JWT assertion, got %q", form.Get("assertion"))
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("unable to decode JWT payload: %v", err)
	}
	claims := map[string]interface{}{}
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatalf("unable to parse JWT payload: %v", err)
	}
	return claims
}

func TestNewSheetsHTTPClient(t *testing.T) {
	scopes := []string{"https://www.googleapis.com/auth/spreadsheets"}

	tests := []struct {
		name string
		// setup returns the configuration; it may set environment variables.
		setup       func(t *testing.T) *model.ExportConfig
		wantErr     string
		anyErr      bool
		wantSubject string
	}{
		{
			name: "service account key",
			setup: func(t *testing.T) *model.ExportConfig {
				return &model.ExportConfig{
					GoogleServiceAccountKeyFilePath: writeTempFile(t, "key.json", serviceAccountKeyJSON(t)),
				}
			},
		},
		{
			name: "service account key with subject",
			setup: func(t *testing.T) *model.ExportConfig {
				return &model.ExportConfig{
					GoogleServiceAccountKeyFilePath: writeTempFile(t, "key.json", serviceAccountKeyJSON(t)),
					GoogleSubject:                   "someone@example.com",
				}
			},
			wantSubject: "someone@example.com",
		},
		{
			name: "service account key file missing",
			setup: func(t *testing.T) *model.ExportConfig {
				return &model.ExportConfig{
					GoogleServiceAccountKeyFilePath: filepath.Join(t.TempDir(), "missing.json"),
				}
			},
			wantErr: "unable to open file",
		},
		{
			name: "service account key of another credential type",
			setup: func(t *testing.T) *model.ExportConfig {
				return &model.ExportConfig{
					GoogleServiceAccountKeyFilePath: writeTempFile(t, "key.json", []byte(`{"type":"authorized_user"}`)),
				}
			},
			wantErr: "unable to parse service account key",
		},
		{
			name: "application default credentials",
			setup: func(t *testing.T) *model.ExportConfig {
				t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", writeTempFile(t, "adc.json", serviceAccountKeyJSON(t)))
				return &model.ExportConfig{GoogleUseApplicationDefaultCredentials: true}
			},
		},
		{
			name: "application default credentials with subject",
			setup: func(t *testing.T) *model.ExportConfig {
				t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", writeTempFile(t, "adc.json", serviceAccountKeyJSON(t)))
				return &model.ExportConfig{
					GoogleUseApplicationDefaultCredentials: true,
					GoogleSubject:                          "delegate@example.com",
				}
			},
			wantSubject: "delegate@example.com",
		},
		{
			name: "application default credentials file missing",
			setup: func(t *testing.T) *model.ExportConfig {
				t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(t.TempDir(), "missing.json"))
				return &model.ExportConfig{GoogleUseApplicationDefaultCredentials: true}
			},
			wantErr: "unable to find default credentials",
		},
		{
			name: "user client secret missing",
			setup: func(t *testing.T) *model.ExportConfig {
				return &model.ExportConfig{
					GoogleClientSecretFilePath: filepath.Join(t.TempDir(), "missing.json"),
				}
			},
			wantErr: "unable to open file",
		},
		{
			name: "user client secret not a client secret",
			setup: func(t *testing.T) *model.ExportConfig {
				return &model.ExportConfig{
					GoogleClientSecretFilePath: writeTempFile(t, "secret.json", []byte(`{"unexpected":{}}`)),
				}
			},
			wantErr: "no credentials found",
		},
		{
			name: "nothing configured",
			setup: func(t *testing.T) *model.ExportConfig {
				return &model.ExportConfig{}
			},
			// The message for this case is not specific (see report), so
			// only the failure itself is checked.
			anyErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeGoogle{t: t}
			ctx := fake.context()
			config := tt.setup(t)

			client, err := newSheetsHTTPClient(ctx, config, scopes)
			if tt.wantErr != "" || tt.anyErr {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("error %q does not contain %q", err.Error(), tt.wantErr)
				}
				if client != nil {
					t.Errorf("expected nil client on error")
				}
				if n := len(fake.recorded()); n != 0 {
					t.Errorf("expected no HTTP request, got %d", n)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			// The client fetches a token from the fake token endpoint and
			// sends it with the API request.
			resp, err := client.Post("https://sheets.googleapis.com/v4/spreadsheets", "application/json", strings.NewReader("{}"))
			if err != nil {
				t.Fatalf("request through client failed: %v", err)
			}
			_ = resp.Body.Close()

			requests := fake.recorded()
			if len(requests) != 2 {
				t.Fatalf("expected a token request and an API request, got %d requests", len(requests))
			}
			claims := jwtClaims(t, requests[0].body)
			if claims["scope"] != scopes[0] {
				t.Errorf("expected scope %q, got %v", scopes[0], claims["scope"])
			}
			gotSubject, _ := claims["sub"].(string)
			if gotSubject != tt.wantSubject {
				t.Errorf("expected subject %q, got %q", tt.wantSubject, gotSubject)
			}
			if want := "Bearer " + fakeAccessToken; requests[1].auth != want {
				t.Errorf("expected Authorization %q, got %q", want, requests[1].auth)
			}
		})
	}
}

func TestUploadDataList(t *testing.T) {
	value := func(v interface{}) interface{} { return &v }
	dataList := []database.TableData{
		{
			Columns: []string{"id", "joined"},
			Rows:    [][]interface{}{{value(int64(1)), value("2024-01-02")}},
		},
		{
			Columns: []string{"amount"},
			Rows:    [][]interface{}{{value(12.5)}, {value(nil)}},
		},
	}
	sheetsConfig := []model.SheetConfig{
		{Name: "users", Columns: []model.ColumnConfig{{Index: 1, DataType: "date", Format: "yyyy-MM-dd"}}},
		{Name: "payments", Columns: []model.ColumnConfig{{Index: 0, DataType: "money"}}},
	}

	// Every API call of a successful upload of dataList, in order.
	allCalls := []string{
		"POST /v4/spreadsheets",
		"POST /v4/spreadsheets/" + fakeSpreadsheetID + ":batchUpdate",
		"PUT /v4/spreadsheets/" + fakeSpreadsheetID + "/values/users!A1",
		"PUT /v4/spreadsheets/" + fakeSpreadsheetID + "/values/users!A2",
		"POST /v4/spreadsheets/" + fakeSpreadsheetID + ":batchUpdate",
		"POST /v4/spreadsheets/" + fakeSpreadsheetID + ":batchUpdate",
		"PUT /v4/spreadsheets/" + fakeSpreadsheetID + "/values/payments!A1",
		"PUT /v4/spreadsheets/" + fakeSpreadsheetID + "/values/payments!A2",
		"POST /v4/spreadsheets/" + fakeSpreadsheetID + ":batchUpdate",
	}

	tests := []struct {
		name       string
		data       []database.TableData
		sheets     []model.SheetConfig
		keyMissing bool
		tokenErr   bool
		failAt     int
		noOpener   bool
		wantErr    string
		wantCalls  []string
	}{
		{
			name:      "all sheets uploaded and formatted",
			data:      dataList,
			sheets:    sheetsConfig,
			wantCalls: allCalls,
		},
		{
			name:      "sheet without column formats skips styling",
			data:      dataList[:1],
			sheets:    []model.SheetConfig{{Name: "users"}},
			wantCalls: allCalls[:4],
		},
		{
			name:       "authentication failure",
			data:       dataList,
			sheets:     sheetsConfig,
			keyMissing: true,
			wantErr:    "unable to open file",
		},
		{
			name:      "token rejected",
			data:      dataList,
			sheets:    sheetsConfig,
			tokenErr:  true,
			wantErr:   "invalid_grant",
			wantCalls: []string{},
		},
		{
			name:      "spreadsheet creation fails",
			data:      dataList,
			sheets:    sheetsConfig,
			failAt:    1,
			wantErr:   "fake failure",
			wantCalls: allCalls[:1],
		},
		{
			name:      "sheet creation fails",
			data:      dataList,
			sheets:    sheetsConfig,
			failAt:    2,
			wantErr:   "fake failure",
			wantCalls: allCalls[:2],
		},
		{
			name:      "column header update fails",
			data:      dataList,
			sheets:    sheetsConfig,
			failAt:    3,
			wantErr:   "fake failure",
			wantCalls: allCalls[:3],
		},
		{
			name:      "row update fails",
			data:      dataList,
			sheets:    sheetsConfig,
			failAt:    4,
			wantErr:   "fake failure",
			wantCalls: allCalls[:4],
		},
		{
			name:      "column styling fails",
			data:      dataList,
			sheets:    sheetsConfig,
			failAt:    5,
			wantErr:   "fake failure",
			wantCalls: allCalls[:5],
		},
		{
			name:      "second sheet creation fails",
			data:      dataList,
			sheets:    sheetsConfig,
			failAt:    6,
			wantErr:   "fake failure",
			wantCalls: allCalls[:6],
		},
		{
			name:      "browser cannot be opened",
			data:      dataList,
			sheets:    sheetsConfig,
			noOpener:  true,
			wantErr:   "unable to complete command",
			wantCalls: allCalls,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			argsFile := fakeOpenCommand(t, !tt.noOpener)
			fake := &fakeGoogle{t: t, failAt: tt.failAt, tokenErr: tt.tokenErr}
			keyPath := filepath.Join(t.TempDir(), "missing.json")
			if !tt.keyMissing {
				keyPath = writeTempFile(t, "key.json", serviceAccountKeyJSON(t))
			}
			config := &model.ExportConfig{
				DocumentName:                    "Monthly report",
				Sheets:                          tt.sheets,
				GoogleServiceAccountKeyFilePath: keyPath,
			}

			err := uploadDataList(fake.context(), tt.data, config)

			var calls []string
			for _, r := range fake.recorded() {
				if r.host == "sheets.googleapis.com" {
					calls = append(calls, r.method+" "+r.path)
				}
			}
			if strings.Join(calls, "\n") != strings.Join(tt.wantCalls, "\n") {
				t.Errorf("expected API calls\n%s\ngot\n%s", strings.Join(tt.wantCalls, "\n"), strings.Join(calls, "\n"))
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
			opened, readErr := os.ReadFile(argsFile)
			if readErr != nil {
				t.Fatalf("browser opener was not run: %v", readErr)
			}
			if got := strings.TrimSpace(string(opened)); got != fakeSpreadsheetURL {
				t.Errorf("expected browser to open %q, got %q", fakeSpreadsheetURL, got)
			}
		})
	}
}

// TestUploadDataListRequests checks the content sent to the Sheets API.
func TestUploadDataListRequests(t *testing.T) {
	fakeOpenCommand(t, true)
	fake := &fakeGoogle{t: t}
	value := func(v interface{}) interface{} { return &v }
	data := []database.TableData{
		{Columns: []string{"id"}, Rows: [][]interface{}{{value(int64(1))}}},
		{Columns: []string{"amount", "paid"}, Rows: [][]interface{}{{value(12.5), value(true)}, {value(nil), value(false)}}},
	}
	config := &model.ExportConfig{
		DocumentName: "Monthly report",
		Sheets: []model.SheetConfig{
			{Name: "users"},
			{Name: "payments", Columns: []model.ColumnConfig{{Index: 0, DataType: "money"}}},
		},
		GoogleServiceAccountKeyFilePath: writeTempFile(t, "key.json", serviceAccountKeyJSON(t)),
	}

	if err := uploadDataList(fake.context(), data, config); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	bodies := map[string][]string{}
	for _, r := range fake.recorded() {
		key := r.method + " " + r.path
		bodies[key] = append(bodies[key], r.body)
	}
	checks := []struct {
		call     string
		index    int
		contains []string
	}{
		{call: "POST /v4/spreadsheets", contains: []string{`"title":"Monthly report"`}},
		{call: "POST /v4/spreadsheets/" + fakeSpreadsheetID + ":batchUpdate", index: 0, contains: []string{`"updateSheetProperties"`, `"title":"users"`}},
		{call: "POST /v4/spreadsheets/" + fakeSpreadsheetID + ":batchUpdate", index: 1, contains: []string{`"addSheet"`, `"title":"payments"`}},
		{call: "POST /v4/spreadsheets/" + fakeSpreadsheetID + ":batchUpdate", index: 2, contains: []string{fmt.Sprintf(`"sheetId":%d`, fakeAddedSheetID), `"type":"NUMBER"`}},
		{call: "PUT /v4/spreadsheets/" + fakeSpreadsheetID + "/values/payments!A1", contains: []string{`["amount","paid"]`}},
		{call: "PUT /v4/spreadsheets/" + fakeSpreadsheetID + "/values/payments!A2", contains: []string{`["12.5","1"]`, `["NULL","0"]`}},
	}
	for _, c := range checks {
		list := bodies[c.call]
		if c.index >= len(list) {
			t.Errorf("%s: expected at least %d requests, got %d", c.call, c.index+1, len(list))
			continue
		}
		for _, s := range c.contains {
			if !strings.Contains(list[c.index], s) {
				t.Errorf("%s #%d: body %s does not contain %s", c.call, c.index, list[c.index], s)
			}
		}
	}
}

func TestSheetColumnFormats(t *testing.T) {
	date := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	timestamp := date.Add(time.Minute)
	for _, tt := range []struct {
		name    string
		values  []interface{}
		columns []model.ColumnConfig
		want    model.ColumnConfig
	}{
		{name: "empty"},
		{name: "all null", values: []interface{}{nil, nil}},
		{name: "mixed", values: []interface{}{date, "2024-01-03"}},
		{name: "no guess from bytes", values: []interface{}{[]byte("2024-01-02")}},
		{name: "no guess from numbers", values: []interface{}{1.25}},
		{name: "date", values: []interface{}{nil, date}, want: model.ColumnConfig{DataType: "date", Format: "yyyy-mm-dd"}},
		{name: "later time", values: []interface{}{date, timestamp}, want: model.ColumnConfig{DataType: "date", Format: "yyyy-mm-dd hh:mm:ss"}},
		{
			name: "custom pattern", values: []interface{}{timestamp},
			columns: []model.ColumnConfig{{Format: "dd-MM-yyyy"}},
			want:    model.ColumnConfig{DataType: "date", Format: "dd-MM-yyyy"},
		},
		{
			name: "explicit date on text", values: []interface{}{"2024-01-02"},
			columns: []model.ColumnConfig{{DataType: "date", Format: "yyyy"}},
			want:    model.ColumnConfig{DataType: "date", Format: "yyyy"},
		},
		{
			name: "explicit type wins", values: []interface{}{timestamp},
			columns: []model.ColumnConfig{{DataType: "money"}, {Format: "yyyy"}},
			want:    model.ColumnConfig{DataType: "money"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			data := database.TableData{Columns: []string{"value"}}
			for i := range tt.values {
				data.Rows = append(data.Rows, []interface{}{&tt.values[i]})
			}
			got := sheetColumnFormats(data, tt.columns)
			if tt.want.DataType == "" {
				if got != nil {
					t.Errorf("got %v, want nil to skip styling", got)
				}
			} else if len(got) != 1 || got[0] != tt.want {
				t.Errorf("got %v, want [%v]", got, tt.want)
			}
		})
	}
}

func TestUploadInferredDateFormat(t *testing.T) {
	fakeOpenCommand(t, true)
	db, _ := newFakeDB(t, map[string]fakeResult{
		"orders": {
			columns: []string{"id", "created", "amount", "label"},
			rows: [][]driver.Value{
				{int64(1), nil, 12.5, "2024-01-02"},
				{int64(2), time.Date(2024, 1, 2, 15, 4, 5, 123000000, time.UTC), 8.0, "001"},
			},
		},
	})
	config := &model.ExportConfig{
		DocumentName:                    "Report",
		Sheets:                          []model.SheetConfig{{Name: "orders", Query: "orders"}},
		GoogleServiceAccountKeyFilePath: writeTempFile(t, "key.json", serviceAccountKeyJSON(t)),
	}
	data, err := getData(db, config.Sheets, nil)
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeGoogle{t: t}
	if err := uploadDataList(fake.context(), data, config); err != nil {
		t.Fatal(err)
	}
	requests := fake.recorded()
	if len(requests) == 0 {
		t.Fatal("expected requests to the Sheets API")
	}
	body := requests[len(requests)-1].body
	for _, want := range []string{`"startColumnIndex":1`, `"endColumnIndex":2`, `"type":"DATE"`, `"pattern":"yyyy-mm-dd hh:mm:ss.000"`} {
		if !strings.Contains(body, want) {
			t.Errorf("expected %s in column style request, got %s", want, body)
		}
	}
	if strings.Count(body, `"repeatCell"`) != 1 {
		t.Errorf("expected only the created column to be styled, got %s", body)
	}
}

func TestRunSheetExport(t *testing.T) {
	tests := []struct {
		name    string
		config  func(t *testing.T) *model.ExportConfig
		wantErr string
	}{
		{
			name: "unsupported database type",
			config: func(t *testing.T) *model.ExportConfig {
				return &model.ExportConfig{DatabaseType: "sqlite"}
			},
			wantErr: "un-supported database type [sqlite]",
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
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeGoogle{t: t}
			err := runSheetExport(fake.context(), tt.config(t), nil)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error %q does not contain %q", err.Error(), tt.wantErr)
			}
			if n := len(fake.recorded()); n != 0 {
				t.Errorf("expected no Google request, got %d", n)
			}
		})
	}
}
