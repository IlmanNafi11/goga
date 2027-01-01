package platform

// Statement counter for tests: the driver connector is wrapped so every
// statement a connection executes is counted, whether it came from the pool
// (DB.QueryContext), a transaction (Tx.ExecContext) or a prepared statement.
// The harness exists for the N+1 and query-count assertions of plan v16; a
// production build pays one atomic add per statement, nothing else.

import (
	"context"
	"database/sql/driver"
	"sync/atomic"

	"modernc.org/sqlite"
)

// countingConnector wraps the sqlite connector and counts every statement its
// connections run. The wrapped conns and stmts forward every optional driver
// interface database/sql looks for, so wrapping changes nothing else.
type countingConnector struct {
	driver.Connector
	n *atomic.Int64
}

func newCountingConnector(dsn string) (driver.Connector, *atomic.Int64, error) {
	base, err := sqlite.NewConnector(dsn)
	if err != nil {
		return nil, nil, err
	}
	n := &atomic.Int64{}
	return countingConnector{Connector: base, n: n}, n, nil
}

func (cc countingConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := cc.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &countingConn{Conn: conn, n: cc.n}, nil
}

// countingConn forwards driver.Conn and every optional interface the sqlite
// connection implements, counting each statement.
type countingConn struct {
	driver.Conn
	n *atomic.Int64
}

func (c *countingConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.n.Add(1)
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

func (c *countingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.n.Add(1)
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}

func (c *countingConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	st, err := c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	return &countingStmt{Stmt: st, n: c.n}, nil
}

func (c *countingConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}

func (c *countingConn) Ping(ctx context.Context) error {
	if p, ok := c.Conn.(driver.Pinger); ok {
		return p.Ping(ctx)
	}
	return nil
}

func (c *countingConn) ResetSession(ctx context.Context) error {
	if r, ok := c.Conn.(driver.SessionResetter); ok {
		return r.ResetSession(ctx)
	}
	return nil
}

func (c *countingConn) IsValid() bool {
	if v, ok := c.Conn.(driver.Validator); ok {
		return v.IsValid()
	}
	return true
}

// Unwrap exposes the wrapped conn so driver-level features (sqlite's Limit)
// still see through the wrapper.
func (c *countingConn) Unwrap() driver.Conn { return c.Conn }

// countingStmt counts each execution of a prepared statement (the prepare
// itself is not a statement execution).
type countingStmt struct {
	driver.Stmt
	n *atomic.Int64
}

func (s *countingStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	s.n.Add(1)
	return s.Stmt.(driver.StmtExecContext).ExecContext(ctx, args)
}

func (s *countingStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	s.n.Add(1)
	return s.Stmt.(driver.StmtQueryContext).QueryContext(ctx, args)
}
