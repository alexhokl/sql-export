package command

import (
	"context"
	"fmt"
	"net/http"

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

		var columnConfig []googleapi.ColumnFormatConfig
		for _, c := range config.Sheets[index].Columns {
			columnConfig = append(columnConfig, c)
		}

		errFormat := googleapi.UpdateColumnStyles(
			service,
			document,
			sheetId,
			columnConfig,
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
