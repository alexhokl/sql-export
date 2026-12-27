# SQL export CLI [![Build Status](https://travis-ci.org/alexhokl/sql-export.svg?branch=master)](https://travis-ci.org/alexhokl/sql-export)

A command line tool to dump SQL data using T-SQL query

Usage:
  sql-export [command]

### Available Commands

Command | Description
---     | ---
screen  | Dump data from database and print it on screen
gsheets | Dump data from database and upload onto Google Sheets

Use "sql-export [command] --help" for more information about a command.

Example:
  `sql-export gsheets -c config.yml`

### Sample configuration

##### `config.yml`

```yml
database_type: mssql
database:
  server: example.com
  port: 1433
  name: Northwind
  username: sa
  password: pass
google_client_secret_file_path: ~/Downloads/client-secret.json
document_name: Google.DocumentExport.Example
sheets:
  - name: users
    query: "SELECT TOP 10 * FROM Users"
    columns:
      - index: 5
        data_type: date
        format: dd-MM-yyyy
```

For `gsheets`, `columns` is optional. A column whose non-NULL values are all
returned by the SQL driver as dates or timestamps gets a date format automatically.
The format includes time and milliseconds when present. To choose your own date
pattern, specify the zero-based `index` and `format` without `data_type`.

Explicit `data_type: date` and `data_type: money` settings take priority. Use
`money` for monetary amounts. Ordinary numbers, date-like text, mixed columns
and columns with no non-NULL values get no inferred formatting.

### Installation

```sh
go install github.com/alexhokl/sql-export@latest
```

### Development

Please visit [Google API console](https://console.cloud.google.com/) to create
an application and enable Google Drive API. From [section Credentials in APIs
and services](https://console.cloud.google.com/apis/credentials), download
credentials file and save it. Configure the path to this file as
`google_client_secret_file_path`.

#### Service accounts

To run `gsheets` without a browser (e.g. from a scheduled job), authenticate as
a GCP service account instead of a user. Enable the Google Sheets API in the
service account's project and set one of:

```yaml
# a JSON key of the service account
google_service_account_key_file_path: /path/to/service-account.json
# or Application Default Credentials (GOOGLE_APPLICATION_CREDENTIALS,
# `gcloud auth application-default login`, or the service account of
# GKE Workload Identity, Cloud Run or GCE)
google_use_application_default_credentials: true
# optional: a Google Workspace user impersonated via domain-wide delegation
google_subject: user@example.com
```

These take precedence over `google_client_secret_file_path`; the key file and
Application Default Credentials cannot be set together. Without
`google_subject`, the spreadsheet is created in the service account's own
Drive, so only the service account can open it.

