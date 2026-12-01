package dema

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/amatsagu/lumo"
	"github.com/mattn/go-sqlite3"
)

var memCounter uint64

type DB struct {
	tablesValue atomic.Pointer[map[reflect.Type]*tableInfo]
	pool        *connPool
	tables      map[reflect.Type]*tableInfo
	mu          sync.RWMutex
	closed      bool
}

type ConnPrepareFunc = func(*sqlite3.SQLiteConn) error

type onConnectionOpt struct {
	fn ConnPrepareFunc
}

func OnConnection(fn ConnPrepareFunc) any {
	return onConnectionOpt{fn: fn}
}

func chainPrepareConn(prev, next ConnPrepareFunc) ConnPrepareFunc {
	if next == nil {
		return prev
	}
	if prev == nil {
		return next
	}
	return func(conn *sqlite3.SQLiteConn) error {
		if err := prev(conn); err != nil {
			return err
		}
		return next(conn)
	}
}

func buildDSN(path string, extraParams []string) string {
	var dsn string
	isMem := false
	if path == ":memory:" {
		id := atomic.AddUint64(&memCounter, 1)
		dsn = fmt.Sprintf("file:memdb_%d?mode=memory&cache=shared", id)
		isMem = true
	} else {
		dsn = path
		if strings.Contains(dsn, "mode=memory") || strings.Contains(dsn, ":memory:") {
			isMem = true
		}
	}

	var params []string
	for _, p := range extraParams {
		p = strings.TrimLeft(p, "?&")
		if p != "" {
			params = append(params, p)
		}
	}

	if !isMem {
		combined := dsn + "&" + strings.Join(params, "&")
		hasJournal := strings.Contains(combined, "_journal_mode=") || strings.Contains(combined, "_journal=")
		isReadOnly := strings.Contains(combined, "mode=ro") || strings.Contains(combined, "immutable=1") || strings.Contains(combined, "immutable=true")
		if !hasJournal && !isReadOnly {
			params = append(params, "_journal_mode=WAL")
		}
	}

	if len(params) > 0 {
		sep := "?"
		if strings.ContainsRune(dsn, '?') {
			sep = "&"
		}
		dsn += sep + strings.Join(params, "&")
	}
	return dsn
}

func Open(path string, opts ...any) (*DB, error) {
	poolSize := 10
	var dsnOpts []string
	var prepareConn ConnPrepareFunc
	var extensions []string

	for _, opt := range opts {
		switch o := opt.(type) {
		case int:
			if o > 0 {
				poolSize = o
			}
		case string:
			if o != "" {
				dsnOpts = append(dsnOpts, o)
			}
		case ConnPrepareFunc:
			prepareConn = chainPrepareConn(prepareConn, o)
		case onConnectionOpt:
			prepareConn = chainPrepareConn(prepareConn, o.fn)
		case *sqlite3.SQLiteDriver:
			if o != nil {
				if len(o.Extensions) > 0 {
					extensions = append(extensions, o.Extensions...)
				}
				if o.ConnectHook != nil {
					prepareConn = chainPrepareConn(prepareConn, o.ConnectHook)
				}
			}
		}
	}

	dsn := buildDSN(path, dsnOpts)
	drv := &sqlite3.SQLiteDriver{
		Extensions:  extensions,
		ConnectHook: prepareConn,
	}

	pool, err := newConnPool(dsn, poolSize, drv)
	if err != nil {
		le := lumo.WrapError(err).
			Include("dema_operation", "OPEN").
			Include("dema_path", path).
			Include("dema_pool_size", poolSize)
		if dsn != path {
			le.Include("dema_dsn", dsn)
		}
		hint, expected := diagnoseOpenError(path, dsn)
		if hint != "" {
			le.Include("dema_hint", hint)
		}
		return nil, le.Include("dema_expected", expected)
	}

	tablesMap := make(map[reflect.Type]*tableInfo)
	db := &DB{
		pool:   pool,
		tables: tablesMap,
	}
	db.tablesValue.Store(&tablesMap)
	return db, nil
}

func (db *DB) Close() error {
	db.mu.Lock()
	defer db.mu.Unlock()

	if db.closed {
		return nil
	}
	db.closed = true

	if err := db.pool.Close(); err != nil {
		return lumo.WrapError(err).
			Include("dema_operation", "CLOSE").
			Include("dema_expected", "successful pool closure")
	}
	return nil
}

func (db *DB) Table[T any](name string, onInsert, onUpdate, onDelete func(*T) error) {
	db.mu.Lock()
	defer db.mu.Unlock()

	typ, _ := getModelType[T]()
	if typ == nil {
		panic("dema: model type cannot be nil")
	}
	if typ.Kind() != reflect.Struct {
		panic(fmt.Sprintf("dema: model type %s must be a struct", typ.String()))
	}

	if _, exists := db.tables[typ]; exists {
		panic(fmt.Sprintf("dema: table for type %s is already registered", typ.String()))
	}

	info, err := newTableInfo(name, onInsert, onUpdate, onDelete)
	if err != nil {
		panic(err)
	}

	db.tables[typ] = info
	globalTableNames.Store(typ, name)
	newMap := make(map[reflect.Type]*tableInfo, len(db.tables))
	for k, v := range db.tables {
		newMap[k] = v
	}
	db.tablesValue.Store(&newMap)
}

func (db *DB) tableInfo(typ reflect.Type) *tableInfo {
	if p := db.tablesValue.Load(); p != nil {
		return (*p)[typ]
	}
	return nil
}

func (db *DB) getTableInfo(typ reflect.Type) (*tableInfo, error) {
	if typ != nil {
		if info := db.tableInfo(typ); info != nil {
			return info, nil
		}
	}
	typeName := "<nil>"
	if typ != nil {
		typeName = typ.String()
	}
	return nil, lumo.WrapString("table for type %s is not registered", typeName).
		Include("dema_table", "(unregistered)").
		Include("dema_type", typeName).
		Include("dema_operation", "LOOKUP").
		Include("dema_expected", "table registered via db.Table[T](...)")
}

func diagnoseOpenError(path, dsn string) (hint, expected string) {
	expected = "accessible database path and valid connection options"
	if path == "" || path == ":memory:" || strings.Contains(dsn, "mode=memory") {
		return "", expected
	}

	fsPath := path
	if strings.HasPrefix(fsPath, "file:") {
		fsPath = strings.TrimPrefix(fsPath, "file:")
		if q := strings.IndexByte(fsPath, '?'); q >= 0 {
			fsPath = fsPath[:q]
		}
	} else if strings.ContainsAny(fsPath, "?#") {
		return "path contains '?' or '#' without a file: URI prefix; sqlite interprets those as URI query/fragment markers", "valid filesystem path or properly escaped file: URI"
	}

	if fsPath == "" {
		return "", expected
	}

	if info, err := os.Stat(fsPath); err == nil && info.IsDir() {
		return fmt.Sprintf("path %q is a directory, not a database file", fsPath), "database file path instead of a directory"
	}

	dir := filepath.Dir(fsPath)
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			return fmt.Sprintf("parent directory %q does not exist (sqlite does not create missing directories)", dir), "existing parent directory"
		}
		if os.IsPermission(err) {
			return fmt.Sprintf("permission denied accessing directory %q", dir), "readable/writable parent directory"
		}
	}
	return "", expected
}

func formatErrSQL(sql string) string {
	const maxLen = 240
	if len(sql) <= maxLen {
		return sql
	}
	return sql[:maxLen] + "..."
}
