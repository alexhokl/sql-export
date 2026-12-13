package command

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
)

// fakeResult is the canned answer of fakeConnector to one query.
type fakeResult struct {
	columns []string
	rows    [][]driver.Value
	err     error // returned by the query itself
	rowsErr error // returned by Next after all rows are read
}

// fakeConnector is an in-process database/sql connector answering queries
// with canned results and recording every query it receives.
type fakeConnector struct {
	mu      sync.Mutex
	results map[string]fakeResult
	queries []string
}

func newFakeDB(t *testing.T, results map[string]fakeResult) (*sql.DB, *fakeConnector) {
	t.Helper()
	c := &fakeConnector{results: results}
	db := sql.OpenDB(c)
	t.Cleanup(func() { _ = db.Close() })
	return db, c
}

func (c *fakeConnector) Connect(context.Context) (driver.Conn, error) {
	return &fakeConn{connector: c}, nil
}

func (c *fakeConnector) Driver() driver.Driver { return fakeDriver{} }

func (c *fakeConnector) recordedQueries() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.queries...)
}

type fakeDriver struct{}

func (fakeDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("fakeDriver: use sql.OpenDB with fakeConnector")
}

type fakeConn struct {
	connector *fakeConnector
}

func (c *fakeConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("fakeConn: prepared statements are not supported")
}

func (c *fakeConn) Close() error { return nil }

func (c *fakeConn) Begin() (driver.Tx, error) {
	return nil, errors.New("fakeConn: transactions are not supported")
}

func (c *fakeConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.connector.mu.Lock()
	c.connector.queries = append(c.connector.queries, query)
	result, ok := c.connector.results[query]
	c.connector.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("fakeConn: unexpected query %q", query)
	}
	if result.err != nil {
		return nil, result.err
	}
	return &fakeRows{result: result}, nil
}

type fakeRows struct {
	result fakeResult
	next   int
}

func (r *fakeRows) Columns() []string { return r.result.columns }

func (r *fakeRows) Close() error { return nil }

func (r *fakeRows) Next(dest []driver.Value) error {
	if r.next >= len(r.result.rows) {
		if r.result.rowsErr != nil {
			return r.result.rowsErr
		}
		return io.EOF
	}
	copy(dest, r.result.rows[r.next])
	r.next++
	return nil
}

// closedLocalPort returns a TCP port on 127.0.0.1 that nothing listens on,
// so that connecting to it fails at once with "connection refused".
func closedLocalPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("unable to listen on 127.0.0.1: %v", err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	if err := l.Close(); err != nil {
		t.Fatalf("unable to close listener: %v", err)
	}
	return port
}
