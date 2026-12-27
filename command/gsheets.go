package command

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/alexhokl/helper/cli"
	"github.com/alexhokl/helper/database"
	"github.com/alexhokl/helper/googleapi"
	"github.com/alexhokl/sql-export/model"
	"github.com/spf13/cobra"
)

type gsheetsOption struct {
	configOption
}

func NewGSheetsCommand(cli *ManagerCli) *cobra.Command {
	opts := gsheetsOption{}

	cmd := &cobra.Command{
		Use:   "gsheets",
		Short: "Export data onto a Google Sheets",
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 0 {
				return cli.ShowHelp(cmd, args)
			}
			config, replacements, err := loadConfigWithReplacements(opts.configOption)
			if err != nil {
				return err
			}
			return runSheetExport(cmd.Context(), config, replacements)
		},
	}

	flags := cmd.Flags()
	flags.StringVarP(&opts.configFilePath, "config", "c", "", "path to configuration file")
	flags.StringArrayVarP(&opts.replacements, "replace", "r", []string{}, "replacements to SQL queries (in format key:value)")

	return cmd
}

func runSheetExport(ctx context.Context, config *model.ExportConfig, replacements map[string]string) error {
	conn, err := getDatabaseConnection(config)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	dataList, err := getData(conn, config.Sheets, replacements)
	if err != nil {
		return err
	}

	errUpload := uploadDataList(ctx, dataList, config)
	if errUpload != nil {
		return errUpload
	}

	return nil
}

func uploadDataList(ctx context.Context, list []database.TableData, config *model.ExportConfig) error {
	scopes := []string{
		"https://www.googleapis.com/auth/spreadsheets",
	}
	httpClient, errAuth := newSheetsHTTPClient(ctx, config, scopes)
	if errAuth != nil {
		return errAuth
	}

	service, errCreateService := googleapi.NewSpreadsheetService(ctx, httpClient)
	if errCreateService != nil {
		return errCreateService
	}

	document, errCreateDocument := googleapi.CreateSpreadSheet(service, config.DocumentName)
	if errCreateDocument != nil {
		return errCreateDocument
	}

	for index, data := range list {
		sheetId, errCreate := googleapi.CreateSheet(
			service,
			document,
			index,
			config.Sheets[index].Name,
			data.Rows,
			data.Columns,
		)
		if errCreate != nil {
			return errCreate
		}

		errColumns := googleapi.UpdateColumnHeaders(
			service,
			document,
			config.Sheets[index].Name,
			data.Columns,
		)
		if errColumns != nil {
			return errColumns
		}

		errRows := googleapi.UpdateRows(
			service,
			document,
			config.Sheets[index].Name,
			data.Rows,
		)
		if errRows != nil {
			return errRows
		}

		errFormat := googleapi.UpdateColumnStyles(
			service,
			document,
			sheetId,
			sheetColumnFormats(data, config.Sheets[index].Columns),
		)
		if errFormat != nil {
			return errFormat
		}
	}

	fmt.Printf("spreadsheet has been created on [%s]\n", document.SpreadsheetUrl)
	if err := cli.OpenInBrowser(document.SpreadsheetUrl); err != nil {
		return err
	}

	return nil
}

func sheetColumnFormats(data database.TableData, columns []model.ColumnConfig) []googleapi.ColumnFormatConfig {
	var formats []googleapi.ColumnFormatConfig
	configured := make(map[int]model.ColumnConfig, len(columns))
	for _, column := range columns {
		if column.DataType != "" {
			formats = append(formats, column)
		}
		// An explicit type always wins, even if the index is listed twice.
		if configured[column.Index].DataType == "" {
			configured[column.Index] = column
		}
	}

	for index := range data.Columns {
		column := configured[index]
		if column.DataType != "" {
			continue
		}
		pattern := inferDatePattern(data.Rows, index)
		if pattern == "" {
			continue
		}
		column.Index = index
		column.DataType = "date"
		if column.Format == "" {
			column.Format = pattern
		}
		formats = append(formats, column)
	}
	return formats
}

// database.GetData scans each SQL value into a *interface{}. Only infer
// dates when every non-NULL value is a time.Time. A number alone cannot
// distinguish money from an ID or a measurement.
func inferDatePattern(rows [][]interface{}, index int) string {
	var hasDate, hasTime, hasMilliseconds bool
	for _, row := range rows {
		if index >= len(row) {
			return ""
		}
		cell, ok := row[index].(*interface{})
		if !ok || cell == nil {
			return ""
		}
		if *cell == nil {
			continue
		}
		value, ok := (*cell).(time.Time)
		if !ok {
			return ""
		}
		hasDate = true
		hasTime = hasTime || value.Hour() != 0 || value.Minute() != 0 || value.Second() != 0
		hasMilliseconds = hasMilliseconds || value.Nanosecond() != 0
	}
	switch {
	case hasMilliseconds:
		return "yyyy-mm-dd hh:mm:ss.000"
	case hasTime:
		return "yyyy-mm-dd hh:mm:ss"
	case hasDate:
		return "yyyy-mm-dd"
	default:
		return ""
	}
}

// newSheetsHTTPClient returns an HTTP client authenticated by the method set
// in the configuration: a service account key, Application Default
// Credentials, or a user signing in with the OAuth client secret.
func newSheetsHTTPClient(ctx context.Context, config *model.ExportConfig, scopes []string) (*http.Client, error) {
	var opts []googleapi.ServiceAccountOption
	if config.GoogleSubject != "" {
		opts = append(opts, googleapi.WithSubject(config.GoogleSubject))
	}

	switch config.GoogleAuthMethod() {
	case model.GoogleAuthServiceAccountKey:
		return googleapi.NewServiceAccountHttpClient(ctx, config.GoogleServiceAccountKeyFilePath, scopes, opts...)
	case model.GoogleAuthApplicationDefault:
		return googleapi.NewDefaultHttpClient(ctx, scopes, opts...)
	default:
		client, err := googleapi.New(ctx, config.GoogleClientSecretFilePath, nil, scopes)
		if err != nil {
			return nil, err
		}
		if _, err := client.GetToken(); err != nil {
			return nil, err
		}
		return client.NewHttpClient(), nil
	}
}
