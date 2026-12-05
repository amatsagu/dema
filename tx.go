package dema

import (
	"context"
	"reflect"
	"sync"
	"unsafe"

	"github.com/amatsagu/lumo"
)

type Tx struct {
	db   *DB
	conn *pooledConn
	ctx  context.Context
	mu   sync.Mutex
	done bool
}

func (db *DB) Transaction(ctx context.Context) (*Tx, error) {
	return db.beginTransaction(ctx, "BEGIN;", "BEGIN")
}

// ImmediateTransaction starts a transaction that takes SQLite's write lock
// before the first statement. Use it for write transactions to avoid a
// deferred lock upgrade failing after the transaction has already started.
func (db *DB) ImmediateTransaction(ctx context.Context) (*Tx, error) {
	return db.beginTransaction(ctx, "BEGIN IMMEDIATE;", "BEGIN IMMEDIATE")
}

func (db *DB) beginTransaction(ctx context.Context, statement, operation string) (*Tx, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	conn, err := db.pool.Take(ctx)
	if err != nil {
		return nil, lumo.WrapError(err).
			Include("dema_operation", "TRANSACTION").
			Include("dema_expected", "connection from pool")
	}

	if err := conn.execSingle(ctx, statement, false, nil); err != nil {
		db.pool.Put(conn)
		return nil, lumo.WrapError(err).
			Include("dema_operation", operation).
			Include("dema_sql", statement).
			Include("dema_expected", "successful transaction start")
	}

	return &Tx{
		db:   db,
		conn: conn,
		ctx:  ctx,
	}, nil
}

func (tx *Tx) Commit() error {
	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.done {
		return lumo.WrapString("transaction is already closed").
			Include("dema_operation", "COMMIT").
			Include("dema_expected", "open transaction")
	}
	tx.done = true
	defer tx.db.pool.Put(tx.conn)

	if _, err := tx.conn.raw.ExecContext(context.Background(), "COMMIT;", nil); err != nil {
		return lumo.WrapError(err).
			Include("dema_operation", "COMMIT").
			Include("dema_sql", "COMMIT;").
			Include("dema_expected", "successful transaction commit")
	}
	return nil
}

func (tx *Tx) Rollback() error {
	tx.mu.Lock()
	defer tx.mu.Unlock()

	if tx.done {
		return nil
	}
	tx.done = true
	defer tx.db.pool.Put(tx.conn)

	if !tx.conn.raw.AutoCommit() {
		if _, err := tx.conn.raw.ExecContext(context.Background(), "ROLLBACK;", nil); err != nil {
			return lumo.WrapError(err).
				Include("dema_operation", "ROLLBACK").
				Include("dema_sql", "ROLLBACK;").
				Include("dema_expected", "successful transaction rollback")
		}
	}
	return nil
}

func (tx *Tx) checkActive() error {
	if tx.done {
		return lumo.WrapString("transaction is already closed").
			Include("dema_operation", "EXEC").
			Include("dema_expected", "open transaction")
	}
	if err := tx.ctx.Err(); err != nil {
		return lumo.WrapError(err).
			Include("dema_operation", "EXEC").
			Include("dema_expected", "active context")
	}
	return nil
}

type TxSelectBuilder[T any] struct {
	tx      *Tx
	builder SelectBuilder[T]
}

func (tx *Tx) Select[T any]() *TxSelectBuilder[T] {
	return &TxSelectBuilder[T]{
		tx:      tx,
		builder: tx.db.Select[T](),
	}
}

func (b *TxSelectBuilder[T]) Where(cond Condition) *TxSelectBuilder[T] {
	b.builder = b.builder.Where(cond)
	return b
}

func (b *TxSelectBuilder[T]) OrderBy[V any](field Field[T, V], dir OrderDirection) *TxSelectBuilder[T] {
	b.builder = b.builder.OrderBy(field, dir)
	return b
}

func (b *TxSelectBuilder[T]) Limit(amount int) *TxSelectBuilder[T] {
	b.builder = b.builder.Limit(amount)
	return b
}

func (b *TxSelectBuilder[T]) Page(current, size int) *TxSelectBuilder[T] {
	b.builder = b.builder.Page(current, size)
	return b
}

func (b *TxSelectBuilder[T]) Run(cache bool) ([]T, error) {
	if err := b.tx.checkActive(); err != nil {
		return nil, err
	}

	table := b.builder.table
	isPtrModel := b.builder.isPtrModel
	if table == nil {
		typ, isPtr := getModelType[T]()
		isPtrModel = isPtr
		var err error
		table, err = b.tx.db.getTableInfo(typ)
		if err != nil {
			return nil, err
		}
	}

	scratch := getExecScratch()
	querySQL, args := b.builder.buildSQL(table, scratch.args)
	scratch.args = args

	results, err := executeSelectSQL[T](b.tx.ctx, b.tx.conn, table, isPtrModel, cache, b.builder.hasLim, b.builder.limit, querySQL, scratch)
	putExecScratch(scratch)
	return results, err
}

func (tx *Tx) Insert(args ...any) error {
	if err := tx.checkActive(); err != nil {
		return err
	}
	if len(args) == 0 {
		return nil
	}

	cache := true
	var row any
	singleCandidate := true
	for _, arg := range args {
		if arg == nil {
			continue
		}
		switch a := arg.(type) {
		case context.Context:
			// tx uses its bound context
		case bool:
			cache = a
		default:
			if row == nil && singleCandidate {
				row = arg
			} else {
				singleCandidate = false
				row = nil
			}
		}
	}

	if row != nil && singleCandidate {
		if p, typ, ok := extractSingleRow(row); ok {
			table, err := tx.db.getTableInfo(typ)
			if err != nil {
				return err
			}
			if table.onInsert != nil {
				rowPtr := reflect.New(table.typ)
				copy(unsafe.Slice((*byte)(rowPtr.UnsafePointer()), table.typ.Size()), unsafe.Slice((*byte)(p), table.typ.Size()))
				if err := table.onInsert(rowPtr.Interface()); err != nil {
					return lumo.WrapError(err).
						Include("dema_table", table.name).
						Include("dema_operation", "INSERT").
						Include("dema_expected", "onInsert hook validation")
				}
				p = rowPtr.UnsafePointer()
			}
			return executeInsertSingle(tx.ctx, tx.conn, table, p, cache)
		}
	}

	_, parsedCache, rowVals, err := parseContextCacheAndRows(args)
	if err != nil || len(rowVals) == 0 {
		return err
	}
	cache = parsedCache

	typ := rowVals[0].Type()
	table, err := tx.db.getTableInfo(typ)
	if err != nil {
		return err
	}

	for i := range rowVals {
		if table.onInsert != nil {
			rowPtr := reflect.New(typ)
			rowPtr.Elem().Set(rowVals[i])
			if err := table.onInsert(rowPtr.Interface()); err != nil {
				return lumo.WrapError(err).
					Include("dema_table", table.name).
					Include("dema_operation", "INSERT").
					Include("dema_expected", "onInsert hook validation")
			}
			rowVals[i] = rowPtr.Elem()
		}
	}

	return executeInsertRowVals(tx.ctx, tx.conn, table, rowVals, cache)
}

func (tx *Tx) Upsert(args ...any) error {
	if err := tx.checkActive(); err != nil {
		return err
	}
	if len(args) == 0 {
		return nil
	}

	cache := true
	var row any
	singleCandidate := true
	for _, arg := range args {
		if arg == nil {
			continue
		}
		switch a := arg.(type) {
		case context.Context:
			// tx uses its bound context
		case bool:
			cache = a
		default:
			if row == nil && singleCandidate {
				row = arg
			} else {
				singleCandidate = false
				row = nil
			}
		}
	}

	if row != nil && singleCandidate {
		if p, typ, ok := extractSingleRow(row); ok {
			table, err := tx.db.getTableInfo(typ)
			if err != nil {
				return err
			}
			if len(table.pkCols) == 0 {
				return lumo.WrapString("upsert requires at least one primary key field marked with 'pk' tag").
					Include("dema_table", table.name).
					Include("dema_operation", "UPSERT").
					Include("dema_expected", "primary key definition")
			}
			if table.onInsert != nil {
				rowPtr := reflect.New(table.typ)
				copy(unsafe.Slice((*byte)(rowPtr.UnsafePointer()), table.typ.Size()), unsafe.Slice((*byte)(p), table.typ.Size()))
				if err := table.onInsert(rowPtr.Interface()); err != nil {
					return lumo.WrapError(err).
						Include("dema_table", table.name).
						Include("dema_operation", "UPSERT").
						Include("dema_expected", "onInsert hook validation")
				}
				p = rowPtr.UnsafePointer()
			}
			return executeUpsertSingle(tx.ctx, tx.conn, table, p, cache)
		}
	}

	_, parsedCache, rowVals, err := parseContextCacheAndRows(args)
	if err != nil || len(rowVals) == 0 {
		return err
	}
	cache = parsedCache

	typ := rowVals[0].Type()
	table, err := tx.db.getTableInfo(typ)
	if err != nil {
		return err
	}

	if len(table.pkCols) == 0 {
		return lumo.WrapString("upsert requires at least one primary key field marked with 'pk' tag").
			Include("dema_table", table.name).
			Include("dema_operation", "UPSERT").
			Include("dema_expected", "primary key definition")
	}

	for i := range rowVals {
		if table.onInsert != nil {
			rowPtr := reflect.New(typ)
			rowPtr.Elem().Set(rowVals[i])
			if err := table.onInsert(rowPtr.Interface()); err != nil {
				return lumo.WrapError(err).
					Include("dema_table", table.name).
					Include("dema_operation", "UPSERT").
					Include("dema_expected", "onInsert hook validation")
			}
			rowVals[i] = rowPtr.Elem()
		}
	}

	return executeUpsertRowVals(tx.ctx, tx.conn, table, rowVals, cache)
}

type TxUpdateBuilder[T any] struct {
	tx      *Tx
	builder UpdateBuilder[T]
}

func (tx *Tx) Update[T any](rows ...T) *TxUpdateBuilder[T] {
	return &TxUpdateBuilder[T]{
		tx:      tx,
		builder: tx.db.Update(rows...),
	}
}

func (b *TxUpdateBuilder[T]) Set[V any](field Field[T, V], val V) *TxUpdateBuilder[T] {
	b.builder = b.builder.Set(field, val)
	return b
}

func (b *TxUpdateBuilder[T]) Where(cond Condition) *TxUpdateBuilder[T] {
	b.builder = b.builder.Where(cond)
	return b
}

func (b *TxUpdateBuilder[T]) Row(row T) *TxUpdateBuilder[T] {
	b.builder = b.builder.Row(row)
	return b
}

func (b *TxUpdateBuilder[T]) Run(cache bool) error {
	if err := b.tx.checkActive(); err != nil {
		return err
	}

	table := b.builder.table
	if table == nil {
		typ, _ := getModelType[T]()
		var err error
		table, err = b.tx.db.getTableInfo(typ)
		if err != nil {
			return err
		}
	}

	return b.builder.executeWithConn(b.tx.ctx, b.tx.conn, table, cache)
}

func (b *TxUpdateBuilder[T]) Returning(fields ...any) *TxUpdateReturningBuilder[T] {
	return &TxUpdateReturningBuilder[T]{
		tx:      b.tx,
		builder: b.builder.Returning(fields...),
	}
}

type TxUpdateReturningBuilder[T any] struct {
	tx      *Tx
	builder UpdateReturningBuilder[T]
}

func (b *TxUpdateReturningBuilder[T]) Set[V any](field Field[T, V], val V) *TxUpdateReturningBuilder[T] {
	b.builder = b.builder.Set(field, val)
	return b
}

func (b *TxUpdateReturningBuilder[T]) Where(cond Condition) *TxUpdateReturningBuilder[T] {
	b.builder = b.builder.Where(cond)
	return b
}

func (b *TxUpdateReturningBuilder[T]) Returning(fields ...any) *TxUpdateReturningBuilder[T] {
	b.builder = b.builder.Returning(fields...)
	return b
}

func (b *TxUpdateReturningBuilder[T]) Run(cache bool) ([]T, error) {
	if err := b.tx.checkActive(); err != nil {
		return nil, err
	}
	table := b.builder.builder.table
	typ, isPtrModel := getModelType[T]()
	if table == nil {
		var err error
		table, err = b.tx.db.getTableInfo(typ)
		if err != nil {
			return nil, err
		}
	}

	if table.onUpdate != nil {
		if err := table.onUpdate(nil); err != nil {
			return nil, lumo.WrapError(err).
				Include("dema_table", table.name).
				Include("dema_operation", "UPDATE").
				Include("dema_expected", "onUpdate hook validation")
		}
	}

	return b.builder.executeWithConn(b.tx.ctx, b.tx.conn, table, isPtrModel, cache)
}

func (tx *Tx) UpdateRow(args ...any) error {
	if err := tx.checkActive(); err != nil {
		return err
	}
	if len(args) == 0 {
		return lumo.WrapString("no struct row provided for update").
			Include("dema_operation", "UPDATE").
			Include("dema_expected", "model struct")
	}

	var row any
	if len(args) == 1 {
		row = args[0]
	} else if len(args) == 2 {
		if _, ok := args[0].(context.Context); ok {
			row = args[1]
		}
	}

	if row != nil {
		if p, typ, ok := extractSingleRow(row); ok {
			table, err := tx.db.getTableInfo(typ)
			if err != nil {
				return err
			}
			if len(table.pkCols) == 0 {
				return lumo.WrapString("update requires model with primary key field marked with 'pk' tag").
					Include("dema_table", table.name).
					Include("dema_operation", "UPDATE").
					Include("dema_expected", "primary key definition")
			}
			if table.onUpdate != nil {
				rowPtr := reflect.New(table.typ)
				copy(unsafe.Slice((*byte)(rowPtr.UnsafePointer()), table.typ.Size()), unsafe.Slice((*byte)(p), table.typ.Size()))
				if err := table.onUpdate(rowPtr.Interface()); err != nil {
					return lumo.WrapError(err).
						Include("dema_table", table.name).
						Include("dema_operation", "UPDATE").
						Include("dema_expected", "onUpdate hook validation")
				}
				p = rowPtr.UnsafePointer()
			}
			return executeUpdateRowSingle(tx.ctx, tx.conn, table, p, true)
		}
	}

	_, rowVals, err := parseContextAndRows(args)
	if err != nil || len(rowVals) == 0 {
		return lumo.WrapString("no struct row provided for update").
			Include("dema_operation", "UPDATE").
			Include("dema_expected", "model struct")
	}

	rowVal := rowVals[0]
	typ := rowVal.Type()
	table, err := tx.db.getTableInfo(typ)
	if err != nil {
		return err
	}

	if table.onUpdate != nil {
		rowPtr := reflect.New(typ)
		rowPtr.Elem().Set(rowVal)
		if err := table.onUpdate(rowPtr.Interface()); err != nil {
			return lumo.WrapError(err).
				Include("dema_table", table.name).
				Include("dema_operation", "UPDATE").
				Include("dema_expected", "onUpdate hook validation")
		}
		rowVal = rowPtr.Elem()
	}

	return executeUpdateRowVal(tx.ctx, tx.conn, table, rowVal, true)
}

type TxDeleteBuilder[T any] struct {
	tx      *Tx
	builder DeleteBuilder[T]
}

func (tx *Tx) Delete[T any]() *TxDeleteBuilder[T] {
	return &TxDeleteBuilder[T]{
		tx:      tx,
		builder: tx.db.Delete[T](),
	}
}

func (b *TxDeleteBuilder[T]) Where(cond Condition) *TxDeleteBuilder[T] {
	b.builder = b.builder.Where(cond)
	return b
}

func (b *TxDeleteBuilder[T]) Run(cache bool) error {
	if err := b.tx.checkActive(); err != nil {
		return err
	}

	typ, _ := getModelType[T]()
	table, err := b.tx.db.getTableInfo(typ)
	if err != nil {
		return err
	}

	if b.builder.cond == nil {
		return lumo.WrapString("WHERE condition required for delete").
			Include("dema_table", table.name).
			Include("dema_operation", "DELETE").
			Include("dema_expected", "explicit WHERE condition")
	}

	if table.onDelete != nil {
		if err := table.onDelete(nil); err != nil {
			return lumo.WrapError(err).
				Include("dema_table", table.name).
				Include("dema_operation", "DELETE").
				Include("dema_expected", "onDelete hook validation")
		}
	}

	return b.builder.executeWithConn(b.tx.ctx, b.tx.conn, table, cache)
}

func (b *TxDeleteBuilder[T]) Returning(fields ...any) *TxDeleteReturningBuilder[T] {
	return &TxDeleteReturningBuilder[T]{
		tx:      b.tx,
		builder: b.builder.Returning(fields...),
	}
}

type TxDeleteReturningBuilder[T any] struct {
	tx      *Tx
	builder DeleteReturningBuilder[T]
}

func (b *TxDeleteReturningBuilder[T]) Where(cond Condition) *TxDeleteReturningBuilder[T] {
	b.builder = b.builder.Where(cond)
	return b
}

func (b *TxDeleteReturningBuilder[T]) Returning(fields ...any) *TxDeleteReturningBuilder[T] {
	b.builder = b.builder.Returning(fields...)
	return b
}

func (b *TxDeleteReturningBuilder[T]) Run(cache bool) ([]T, error) {
	if err := b.tx.checkActive(); err != nil {
		return nil, err
	}
	table := b.builder.builder.table
	typ, isPtrModel := getModelType[T]()
	if table == nil {
		var err error
		table, err = b.tx.db.getTableInfo(typ)
		if err != nil {
			return nil, err
		}
	}

	if table.onDelete != nil {
		if err := table.onDelete(nil); err != nil {
			return nil, lumo.WrapError(err).
				Include("dema_table", table.name).
				Include("dema_operation", "DELETE").
				Include("dema_expected", "onDelete hook validation")
		}
	}

	return b.builder.executeWithConn(b.tx.ctx, b.tx.conn, table, isPtrModel, cache)
}

func (tx *Tx) InsertInto[T any](rows ...T) TxInsertBuilder[T] {
	return TxInsertBuilder[T]{
		tx:      tx,
		builder: tx.db.InsertInto(rows...),
	}
}

type TxInsertBuilder[T any] struct {
	tx      *Tx
	builder InsertBuilder[T]
}

func (b TxInsertBuilder[T]) Values(rows ...T) TxInsertBuilder[T] {
	b.builder = b.builder.Values(rows...)
	return b
}

func (b TxInsertBuilder[T]) Returning(fields ...any) TxInsertReturningBuilder[T] {
	return TxInsertReturningBuilder[T]{
		tx:      b.tx,
		builder: b.builder.Returning(fields...),
	}
}

func (b TxInsertBuilder[T]) Run(cache bool) error {
	if err := b.tx.checkActive(); err != nil {
		return err
	}
	if b.builder.hasSingle {
		table := b.builder.table
		typ, isPtr := getModelType[T]()
		if table == nil {
			var err error
			table, err = b.tx.db.getTableInfo(typ)
			if err != nil {
				return err
			}
		}
		var p unsafe.Pointer
		if isPtr {
			p = *(*unsafe.Pointer)(unsafe.Pointer(&b.builder.single))
			if p == nil {
				return nil
			}
		} else {
			p = unsafe.Pointer(&b.builder.single)
		}
		if table.onInsert != nil {
			rowPtr := reflect.New(table.typ)
			copy(unsafe.Slice((*byte)(rowPtr.UnsafePointer()), table.typ.Size()), unsafe.Slice((*byte)(p), table.typ.Size()))
			if err := table.onInsert(rowPtr.Interface()); err != nil {
				return lumo.WrapError(err).
					Include("dema_table", table.name).
					Include("dema_operation", "INSERT").
					Include("dema_expected", "onInsert hook validation")
			}
			p = rowPtr.UnsafePointer()
		}
		return executeInsertSingle(b.tx.ctx, b.tx.conn, table, p, cache)
	}
	if len(b.builder.rows) == 0 {
		return nil
	}
	return b.tx.Insert(b.builder.rows, cache)
}

// RunBatch is the transaction variant of InsertBuilder.RunBatch.
func (b TxInsertBuilder[T]) RunBatch(cache bool) error {
	if err := b.tx.checkActive(); err != nil {
		return err
	}
	if b.builder.hasSingle {
		return b.Run(cache)
	}
	if len(b.builder.rows) == 0 {
		return nil
	}

	table := b.builder.table
	typ, _ := getModelType[T]()
	if table == nil {
		var err error
		table, err = b.tx.db.getTableInfo(typ)
		if err != nil {
			return err
		}
	}

	_, _, rowVals, err := parseContextCacheAndRows([]any{b.builder.rows})
	if err != nil || len(rowVals) == 0 {
		return err
	}
	return executeInsertRowValsBatch(b.tx.ctx, b.tx.conn, table, rowVals, cache)
}

type TxInsertReturningBuilder[T any] struct {
	tx      *Tx
	builder InsertReturningBuilder[T]
}

func (b TxInsertReturningBuilder[T]) Values(rows ...T) TxInsertReturningBuilder[T] {
	b.builder = b.builder.Values(rows...)
	return b
}

func (b TxInsertReturningBuilder[T]) Returning(fields ...any) TxInsertReturningBuilder[T] {
	b.builder = b.builder.Returning(fields...)
	return b
}

func (b TxInsertReturningBuilder[T]) Run(cache bool) ([]T, error) {
	if err := b.tx.checkActive(); err != nil {
		return nil, err
	}
	table := b.builder.builder.table
	typ, isPtrModel := getModelType[T]()
	if table == nil {
		var err error
		table, err = b.tx.db.getTableInfo(typ)
		if err != nil {
			return nil, err
		}
	}
	return b.builder.executeWithConn(b.tx.ctx, b.tx.conn, table, isPtrModel, cache)
}

func (tx *Tx) RawQuery[T any](sql string, cache bool, args ...any) ([]T, error) {
	if err := tx.checkActive(); err != nil {
		return nil, err
	}

	typ, _ := getModelType[T]()
	if isScalarType(typ) {
		return executeRawQueryScalar[T](tx.ctx, tx.conn, sql, cache, args...)
	}

	table, err := tx.db.getTableInfo(typ)
	if err != nil {
		return nil, err
	}

	return executeRawQuery[T](tx.ctx, tx.conn, table, sql, cache, args...)
}

func (tx *Tx) RawExecute(sql string, cache bool, args ...any) error {
	if err := tx.checkActive(); err != nil {
		return err
	}

	return executeRawExecute(tx.ctx, tx.conn, sql, cache, args...)
}

type TxCountBuilder[T any] struct {
	tx      *Tx
	builder CountBuilder[T]
}

func (tx *Tx) Count[T any](field ...any) *TxCountBuilder[T] {
	return &TxCountBuilder[T]{
		tx:      tx,
		builder: tx.db.Count[T](field...),
	}
}

func (b *TxCountBuilder[T]) Where(cond Condition) *TxCountBuilder[T] {
	b.builder = b.builder.Where(cond)
	return b
}

func (b *TxCountBuilder[T]) Limit(amount int) *TxCountBuilder[T] {
	b.builder = b.builder.Limit(amount)
	return b
}

func (b *TxCountBuilder[T]) Offset(amount int) *TxCountBuilder[T] {
	b.builder = b.builder.Offset(amount)
	return b
}

func (b *TxCountBuilder[T]) Page(current, size int) *TxCountBuilder[T] {
	b.builder = b.builder.Page(current, size)
	return b
}

func (b *TxCountBuilder[T]) SQL() string {
	return b.builder.SQL()
}

func (b *TxCountBuilder[T]) Run(cache bool) (int64, error) {
	if err := b.tx.checkActive(); err != nil {
		return 0, err
	}

	table := b.builder.table
	if table == nil {
		typ, _ := getModelType[T]()
		var err error
		table, err = b.tx.db.getTableInfo(typ)
		if err != nil {
			return 0, err
		}
	}

	return b.builder.executeWithConn(b.tx.ctx, b.tx.conn, table, cache)
}
