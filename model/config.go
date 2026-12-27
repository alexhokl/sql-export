package model

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/alexhokl/helper/database"
	yaml "gopkg.in/yaml.v3"
)

// ExportConfig struct
type ExportConfig struct {
	DatabaseType               string          `yaml:"database_type"`
	Database                   database.Config `yaml:"database"`
	DocumentName               string          `yaml:"document_name"`
	Sheets                     []SheetConfig   `yaml:"sheets"`
	GoogleClientSecretFilePath string          `yaml:"google_client_secret_file_path"`
	// GoogleServiceAccountKeyFilePath is the JSON key of a service account
	// used in place of the OAuth client secret.
	GoogleServiceAccountKeyFilePath string `yaml:"google_service_account_key_file_path"`
	// GoogleUseApplicationDefaultCredentials uses Application Default
	// Credentials in place of the OAuth client secret.
	GoogleUseApplicationDefaultCredentials bool `yaml:"google_use_application_default_credentials"`
	// GoogleSubject is the Google Workspace user impersonated by the service
	// account via domain-wide delegation.
	GoogleSubject string `yaml:"google_subject"`
}

// GoogleAuthMethod is the way gsheets authenticates with Google.
type GoogleAuthMethod int

const (
	// GoogleAuthUser signs in as a user with an OAuth client secret.
	GoogleAuthUser GoogleAuthMethod = iota
	// GoogleAuthServiceAccountKey signs in with a service account key file.
	GoogleAuthServiceAccountKey
	// GoogleAuthApplicationDefault signs in with Application Default
	// Credentials.
	GoogleAuthApplicationDefault
)

// GoogleAuthMethod returns the configured way to authenticate with Google.
func (c *ExportConfig) GoogleAuthMethod() GoogleAuthMethod {
	switch {
	case c.GoogleServiceAccountKeyFilePath != "":
		return GoogleAuthServiceAccountKey
	case c.GoogleUseApplicationDefaultCredentials:
		return GoogleAuthApplicationDefault
	default:
		return GoogleAuthUser
	}
}

// SheetConfig struct
type SheetConfig struct {
	Name    string         `yaml:"name"`
	Query   string         `yaml:"query"`
	Columns []ColumnConfig `yaml:"columns,omitempty"`
}

// ColumnConfig struct
type ColumnConfig struct {
	Index    int    `yaml:"index"`
	DataType string `yaml:"data_type"`
	Format   string `yaml:"format"`
}

func (c ColumnConfig) ColumnIndex() int {
	return c.Index
}

func (c ColumnConfig) ColumnDataType() string {
	return c.DataType
}

func (c ColumnConfig) ColumnFormat() string {
	return c.Format
}

// ParseConfig returns configuration from the specified file path
func ParseConfig(filePath string) (*ExportConfig, error) {
	filename, errPath := filepath.Abs(filePath)
	if errPath != nil {
		return nil, errPath
	}
	yamlFile, errIo := os.ReadFile(filepath.Clean(filename))
	if errIo != nil {
		return nil, errIo
	}
	config := ExportConfig{}
	err := yaml.Unmarshal(yamlFile, &config)
	if err != nil {
		return nil, err
	}

	if err := config.Validate(); err != nil {
		return nil, err
	}

	return &config, nil
}

// Validate checks the configuration values
func (c *ExportConfig) Validate() error {
	supportedColumnTypes := map[string]bool{
		"date":  true,
		"money": true,
	}
	if c.GoogleServiceAccountKeyFilePath != "" && c.GoogleUseApplicationDefaultCredentials {
		return fmt.Errorf("google_service_account_key_file_path and google_use_application_default_credentials cannot be used together")
	}
	if c.GoogleSubject != "" && c.GoogleAuthMethod() == GoogleAuthUser {
		return fmt.Errorf("google_subject requires google_service_account_key_file_path or google_use_application_default_credentials")
	}
	for _, sheet := range c.Sheets {
		for _, column := range sheet.Columns {
			if column.DataType != "" && !supportedColumnTypes[column.DataType] {
				return fmt.Errorf(
					"unsupported data_type [%s] on sheet [%s] column index [%d]: expected date or money",
					column.DataType,
					sheet.Name,
					column.Index,
				)
			}
		}
	}
	return nil
}
