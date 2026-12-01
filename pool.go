package dema

import (
	"context"
	"database/sql/driver"
	"errors"
	"strings"
	"sync"

	"github.com/mattn/go-sqlite3"
)

const maxCachedStmtsPerConn = 512

var errPoolClosed = errors.New("sqlite pool is closed")

type pooledConn struct {
	raw   *sqlite3.SQLiteConn
	stmts map[string]*sqlite3.SQLiteStmt
}

func newPooledConn(raw *sqlite3.SQLiteConn) *pooledConn {
	return &pooledConn{
		raw:   raw,
		stmts: make(map[string]*sqlite3.SQLiteStmt, 16),
	}
}

func (c *pooledConn) close() error {
	var firstErr error
	for k, stmt := range c.stmts {
		if err := stmt.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		delete(c.stmts, k)
	}
	if c.raw != nil {
		if err := c.raw.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		c.raw = nil
	}
	return firstErr
}

func (c *pooledConn) getOrPrepare(ctx context.Context, query string) (*sqlite3.SQLiteStmt, error) {
	if stmt, ok := c.stmts[query]; ok {
		return stmt, nil
	}
	s, err := c.raw.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	stmt := s.(*sqlite3.SQLiteStmt)
	if len(c.stmts) >= maxCachedStmtsPerConn {
		for k, old := range c.stmts {
			_ = old.Close()
			delete(c.stmts, k)
			break
		}
	}
	c.stmts[query] = stmt
	return stmt, nil
}

func (c *pooledConn) queryRows(ctx context.Context, query string, cache bool, args []driver.NamedValue) (*sqlite3.SQLiteRows, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	} else {
		ctx = context.Background()
	}
	return c.queryRowsChecked(ctx, query, cache, args)
}

func (c *pooledConn) queryRowsChecked(ctx context.Context, query string, cache bool, args []driver.NamedValue) (*sqlite3.SQLiteRows, error) {
	if cache {
		stmt, err := c.getOrPrepare(ctx, query)
		if err != nil {
			return nil, err
		}
		rows, err := stmt.QueryContext(ctx, args)
		if err != nil {
			return nil, err
		}
		return rows.(*sqlite3.SQLiteRows), nil
	}

	rows, err := c.raw.QueryContext(ctx, query, args)
	if err != nil {
		return nil, err
	}
	return rows.(*sqlite3.SQLiteRows), nil
}

func (c *pooledConn) execSingle(ctx context.Context, query string, cache bool, args []driver.NamedValue) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	} else {
		ctx = context.Background()
	}

	if !cache && len(args) == 0 && ctx.Done() == nil {
		_, err := c.raw.ExecContext(ctx, query, nil)
		return err
	}

	rows, err := c.queryRowsChecked(ctx, query, cache, args)
	if err != nil {
		return err
	}
	return rows.Close()
}

func isSingleStatement(sql string) bool {
	idx := strings.IndexByte(sql, ';')
	if idx < 0 {
		return true
	}
	for i := idx + 1; i < len(sql); i++ {
		b := sql[i]
		if b != ' ' && b != '\t' && b != '\n' && b != '\r' {
			return false
		}
	}
	return true
}

func (c *pooledConn) execRaw(ctx context.Context, query string, cache bool, args []driver.NamedValue) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	} else {
		ctx = context.Background()
	}

	if isSingleStatement(query) {
		return c.execSingle(ctx, query, cache, args)
	}
	_, err := c.raw.ExecContext(ctx, query, args)
	return err
}

type connPool struct {
	mu      sync.Mutex
	free    []*pooledConn
	waiters []chan *pooledConn
	closed  bool
}

func newConnPool(dsn string, poolSize int, drv *sqlite3.SQLiteDriver) (*connPool, error) {
	if poolSize <= 0 {
		poolSize = 10
	}
	free := make([]*pooledConn, 0, poolSize)
	for i := 0; i < poolSize; i++ {
		rawConn, err := drv.Open(dsn)
		if err != nil {
			for _, c := range free {
				_ = c.close()
			}
			return nil, err
		}
		free = append(free, newPooledConn(rawConn.(*sqlite3.SQLiteConn)))
	}
	return &connPool{
		free: free,
	}, nil
}

func (p *connPool) Take(ctx context.Context) (*pooledConn, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, errPoolClosed
	}
	if n := len(p.free); n > 0 {
		c := p.free[n-1]
		p.free[n-1] = nil
		p.free = p.free[:n-1]
		p.mu.Unlock()
		return c, nil
	}
	ch := make(chan *pooledConn, 1)
	p.waiters = append(p.waiters, ch)
	p.mu.Unlock()

	if ctx == nil || ctx.Done() == nil {
		c, ok := <-ch
		if !ok {
			return nil, errPoolClosed
		}
		return c, nil
	}

	select {
	case c, ok := <-ch:
		if !ok {
			return nil, errPoolClosed
		}
		return c, nil
	case <-ctx.Done():
		p.mu.Lock()
		removed := false
		for i, w := range p.waiters {
			if w == ch {
				copy(p.waiters[i:], p.waiters[i+1:])
				p.waiters[len(p.waiters)-1] = nil
				p.waiters = p.waiters[:len(p.waiters)-1]
				removed = true
				break
			}
		}
		p.mu.Unlock()

		if !removed {
			// Put/Close already popped ch under p.mu and filled or closed it.
			if c, ok := <-ch; ok && c != nil {
				p.Put(c)
			}
		}
		return nil, ctx.Err()
	}
}

func (p *connPool) Put(c *pooledConn) {
	if c == nil {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = c.close()
		return
	}
	if len(p.waiters) > 0 {
		ch := p.waiters[0]
		copy(p.waiters, p.waiters[1:])
		p.waiters[len(p.waiters)-1] = nil
		p.waiters = p.waiters[:len(p.waiters)-1]
		// ch is buffered with size 1 and exclusively owned, so sending under p.mu never blocks
		// and ensures any racing ctx.Done() waiter with removed==false immediately sees c.
		ch <- c
		p.mu.Unlock()
		return
	}
	p.free = append(p.free, c)
	p.mu.Unlock()
}

func (p *connPool) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	for _, ch := range p.waiters {
		close(ch)
	}
	p.waiters = nil
	free := p.free
	p.free = nil
	p.mu.Unlock()

	var firstErr error
	for _, c := range free {
		if err := c.close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
