---
name: sql-export
description: Use when the user wants to run sql-export, dump SQL data from MSSQL or PostgreSQL to screen or Google Sheets, author or edit sql-export config files, or troubleshoot sql-export errors. Trigger keywords including 'sql-export', 'dump SQL data', 'Google Sheets export', 'export query results', 'sql-export config'.
---

# SQL export CLI

Exports SQL query results from MSSQL or PostgreSQL to screen or a new Google Sheets document.

## Install / locate binary

```bash
which sql-export || go install github.com/alexhokl/sql-export@latest
```

## Commands

```bash
sql-export screen  -c config.yml [-r key:value ...]   # dump to stdout
sql-export gsheets -c config.yml [-r key:value ...]   # upload to Google Sheets
```

`gsheets` creates a new spreadsheet named `document_name`, one sheet per config entry, and opens the result URL in a browser. Authenticates as a user with an OAuth client secret file (interactive browser consent on each run), or as a GCP service account without a browser (see Service account below).

## Config file reference

### Screen dump

```yaml
database_type: mssql            # mssql or postgres
database:
  server: example.com
  port: 1433
  name: Northwind
  username: sa
  password: pass
sheets:
  - name: users
    query: "SELECT TOP 10 * FROM Users"
```

### Google Sheets export

```yaml
database_type: mssql            # mssql or postgres
database:
  server: example.com
  port: 1433
  name: Northwind
  username: sa
  password: pass
google_client_secret_file_path: ~/Downloads/client-secret.json   # gsheets only
document_name: My Export                                        # gsheets only
sheets:
  - name: users
    query: "SELECT TOP 10 * FROM Users"
```

```yaml
database_type: mssql            # mssql or postgres
database:
  server: example.com
  port: 1433
  name: Northwind
  username: sa
  password: pass
google_client_secret_file_path: ~/Downloads/client-secret.json   # gsheets only
document_name: My Export                                        # gsheets only
sheets:
  - name: users
    query: "SELECT TOP 10 * FROM Users"
    columns:                    # optional, gsheets only
      - index: 5                # zero-based column position
        data_type: date         # date or money ONLY — anything else fails at parse time
        format: dd-MM-yyyy       # cell display format
```

### Service account

Replace `google_client_secret_file_path` with one of these (the first two cannot be combined):

```yaml
google_service_account_key_file_path: /path/to/service-account.json   # JSON key of a service account
google_use_application_default_credentials: true                     # or Application Default Credentials
google_subject: user@example.com    # optional: Workspace user impersonated via domain-wide delegation
```

Without `google_subject` the spreadsheet is created in the service account's own Drive and the opened URL shows "access denied" to the user; set `google_subject` (with domain-wide delegation granted for the `spreadsheets` scope) to create it in the user's Drive. `google_subject` without a service account option is rejected at parse time.

## Authoring / editing workflow

1. Draft or edit the config with the schema above.
2. Validate quickly without touching Google: `sql-export screen -c config.yml` — parse errors (bad `data_type`, duplicate YAML keys, malformed syntax) surface here.
3. Verify output looks correct on screen.
4. Publish: `sql-export gsheets -c config.yml`.

## Replacements

`-r key:value` replaces substrings in `query` strings before execution. Colons are allowed in values (e.g. `-r endpoint:https://example.com`). Duplicate keys are rejected. Longer keys are replaced first, so overlapping keys (e.g. `id` and `user_id`) behave deterministically.

## Troubleshooting

| Error | Cause |
|---|---|
| `unsupported data_type [x]` | Column `data_type` must be `date` or `money` |
| `invalid replacement "x"` | Missing `:` in a `-r` flag |
| `duplicated replacement key` | Same key passed twice via `-r` |
| YAML error with duplicate keys | yaml.v3 rejects duplicate mapping keys (unlike yaml.v2) |
| `configuration file is not specified` | Missing `-c` flag |
