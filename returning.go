package dema

import (
	"context"
	"database/sql/driver"
	"fmt"
	"io"
	"reflect"
	"strings"
	"unsafe"

	"github.com/amatsagu/lumo"
	"github.com/mattn/go-sqlite3"
)

func extractReturningColName(f any) string {
	if f == nil {
		return ""
	}
	switch v := f.(type) {
	case string:
		return v
	case interface{ ColumnName() string }:
		return v.ColumnName()
	case fmt.Stringer:
		return v.String()
	default:
		return extractReturningColNameReflect(f)
	}
}

//go:noinline
func extractReturningColNameReflect(f any) string {
	rv := reflect.ValueOf(f)
	if rv.Kind() == reflect.Struct {
		if fName := rv.FieldByName("Name"); fName.IsValid() && fName.Kind() == reflect.String {
			return fName.String()
		}
	}
	return ""
}

//go:noinline
func collectReturningCols(fields []any) []string {
	cols := make([]string, len(fields))
	for i, f := range fields {
		cols[i] = extractReturningColName(f)
	}
	return cols
}

func parseReturningColNames(table *tableInfo, cols []string) ([]*colInfo, string, error) {
	if len(cols) == 0 {
		return nil, table.returningAllColsSQL, nil
	}

	if len(cols) == 1 {
		name := cols[0]
		if name == "" || name == "*" {
			return nil, table.returningAllColsSQL, nil
		}
		col := table.colByName[name]
		if col == nil {
			return nil, "", lumo.WrapString("unknown column in RETURNING: %s", name).
				Include("dema_table", table.name).
				Include("dema_operation", "RETURNING").
				Include("dema_expected", "valid table column")
		}
		return col.singleColMap, col.quotedName, nil
	}

	colMap := make([]*colInfo, 0, len(cols))
	var sb strings.Builder
	for _, name := range cols {
		if name == "" || name == "*" {
			continue
		}

		col := table.colByName[name]
		if col == nil {
			return nil, "", lumo.WrapString("unknown column in RETURNING: %s", name).
				Include("dema_table", table.name).
				Include("dema_operation", "RETURNING").
				Include("dema_expected", "valid table column")
		}

		colMap = append(colMap, col)
		if len(colMap) > 1 {
			sb.WriteString(", ")
		}
		sb.WriteString(col.quotedName)
	}

	if len(colMap) == 0 {
		return nil, table.returningAllColsSQL, nil
	}
	return colMap, sb.String(), nil
}

func resolveReturningCols(table *tableInfo, numFields uint8, col0 string, cols []string) ([]*colInfo, string, error) {
	if numFields == 0 {
		return nil, table.returningAllColsSQL, nil
	}
	if numFields == 1 {
		if col0 == "" || col0 == "*" {
			return nil, table.returningAllColsSQL, nil
		}
		col := table.colByName[col0]
		if col == nil {
			return nil, "", lumo.WrapString("unknown column in RETURNING: %s", col0).
				Include("dema_table", table.name).
				Include("dema_operation", "RETURNING").
				Include("dema_expected", "valid table column")
		}
		return col.singleColMap, col.quotedName, nil
	}
	return parseReturningColNames(table, cols)
}

func scanReturningRows[T any](rows *sqlite3.SQLiteRows, table *tableInfo, colMap []*colInfo, isPtrModel bool, scratch *execScratch, op, querySQL string) ([]T, error) {
	numCols := len(table.allCols)
	if len(colMap) > 0 {
		numCols = len(colMap)
	}
	dest := scratch.ensureDest(numCols)

	err := rows.Next(dest)
	if err == io.EOF {
		if closeErr := rows.Close(); closeErr != nil {
			return nil, lumo.WrapError(closeErr).
				Include("dema_table", table.name).
				Include("dema_operation", op).
				Include("dema_sql", formatErrSQL(querySQL)).
				Include("dema_expected", "clean result closing")
		}
		return nil, nil
	}
	if err != nil {
		_ = rows.Close()
		return nil, lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", op).
			Include("dema_sql", formatErrSQL(querySQL)).
			Include("dema_expected", "clean row iteration")
	}

	results := make([]T, 0, 1)
	for {
		if isPtrModel {
			elem := reflect.New(table.typ)
			p := elem.UnsafePointer()
			var scanErr error
			if len(colMap) == 0 {
				scanErr = table.scanRowDirectVals(dest, p)
			} else {
				scanErr = table.scanRowMappedVals(dest, colMap, p)
			}
			if scanErr != nil {
				_ = rows.Close()
				return nil, lumo.WrapError(scanErr).
					Include("dema_table", table.name).
					Include("dema_operation", op).
					Include("dema_sql", formatErrSQL(querySQL)).
					Include("dema_expected", "row scan into struct fields")
			}
			results = append(results, elem.Interface().(T))
		} else {
			idx := len(results)
			if idx == cap(results) {
				newCap := cap(results) * 2
				if newCap == 0 {
					newCap = 1
				}
				newRes := make([]T, len(results), newCap)
				copy(newRes, results)
				results = newRes
			}
			results = results[:idx+1]
			rowPtr := unsafe.Pointer(&results[idx])
			var scanErr error
			if len(colMap) == 0 {
				scanErr = table.scanRowDirectVals(dest, rowPtr)
			} else {
				scanErr = table.scanRowMappedVals(dest, colMap, rowPtr)
			}
			if scanErr != nil {
				_ = rows.Close()
				return nil, lumo.WrapError(scanErr).
					Include("dema_table", table.name).
					Include("dema_operation", op).
					Include("dema_sql", formatErrSQL(querySQL)).
					Include("dema_expected", "row scan into struct fields")
			}
		}

		err = rows.Next(dest)
		if err == io.EOF {
			break
		}
		if err != nil {
			_ = rows.Close()
			return nil, lumo.WrapError(err).
				Include("dema_table", table.name).
				Include("dema_operation", op).
				Include("dema_sql", formatErrSQL(querySQL)).
				Include("dema_expected", "clean row iteration")
		}
	}

	if err := rows.Close(); err != nil {
		return nil, lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", op).
			Include("dema_sql", formatErrSQL(querySQL)).
			Include("dema_expected", "clean result closing")
	}
	return results, nil
}

type UpdateReturningBuilder[T any] struct {
	builder   UpdateBuilder[T]
	col0      string
	cols      []string
	numFields uint8
}

func (b UpdateReturningBuilder[T]) Set[V any](field Field[T, V], val V) UpdateReturningBuilder[T] {
	b.builder = b.builder.Set(field, val)
	return b
}

func (b UpdateReturningBuilder[T]) Where(cond Condition) UpdateReturningBuilder[T] {
	b.builder = b.builder.Where(cond)
	return b
}

func (b UpdateReturningBuilder[T]) Returning(fields ...any) UpdateReturningBuilder[T] {
	if len(fields) == 0 {
		b.col0 = ""
		b.cols = nil
		b.numFields = 0
		return b
	}
	if len(fields) == 1 {
		col0 := extractReturningColName(fields[0])
		if col0 == "" || col0 == "*" {
			b.col0 = ""
			b.cols = nil
			b.numFields = 0
			return b
		}
		b.col0 = col0
		b.cols = nil
		b.numFields = 1
		return b
	}
	b.col0 = ""
	b.cols = collectReturningCols(fields)
	b.numFields = 2
	return b
}

func (b UpdateReturningBuilder[T]) SQL() (string, error) {
	table := b.builder.table
	if table == nil {
		typ, _ := getModelType[T]()
		var err error
		table, err = b.builder.db.getTableInfo(typ)
		if err != nil {
			return "", err
		}
	}
	scratch := getExecScratch()
	sql, _, args, err := b.buildSQL(table, scratch.args)
	scratch.args = args
	putExecScratch(scratch)
	return sql, err
}

func (b UpdateReturningBuilder[T]) buildSQL(table *tableInfo, args []driver.NamedValue) (string, []*colInfo, []driver.NamedValue, error) {
	if b.builder.numSets == 0 && !b.builder.hasRow {
		return "", nil, args, lumo.WrapString("no fields specified for update").
			Include("dema_table", table.name).
			Include("dema_operation", "UPDATE").
			Include("dema_expected", "at least one field to update")
	}

	if b.builder.cond == nil {
		return "", nil, args, lumo.WrapString("update requires a WHERE condition to prevent accidental full-table updates").
			Include("dema_table", table.name).
			Include("dema_operation", "UPDATE").
			Include("dema_expected", "explicit WHERE condition")
	}

	colMap, retSQL, err := resolveReturningCols(table, b.numFields, b.col0, b.cols)
	if err != nil {
		return "", nil, args, err
	}

	qb := getQueryBuffer()
	qb.WriteString(`UPDATE "`)
	qb.WriteString(table.name)
	qb.WriteString(`" SET `)

	if b.builder.hasRow {
		var p unsafe.Pointer
		if rowVal := reflect.ValueOf(b.builder.row); rowVal.Kind() == reflect.Pointer {
			p = rowVal.UnsafePointer()
		} else {
			p = unsafe.Pointer(&b.builder.row)
		}
		for i, col := range table.nonPkCols {
			if i > 0 {
				qb.WriteString(", ")
			}
			qb.WriteString(`"`)
			qb.WriteString(col.name)
			qb.WriteString(`" = ?`)
			val, err := col.extractValue(p)
			if err != nil {
				putQueryBuffer(qb)
				return "", nil, args, lumo.WrapError(err).
					Include("dema_table", table.name).
					Include("dema_column", col.name).
					Include("dema_operation", "UPDATE").
					Include("dema_expected", "field value extraction")
			}
			args = appendNamedArg(args, val)
		}
	} else {
		for i := uint8(0); i < b.builder.numSets; i++ {
			if i > 0 {
				qb.WriteString(", ")
			}
			var s setClause
			if i < 4 {
				s = b.builder.sets[i]
			} else {
				s = b.builder.extra[i-4]
			}
			qb.WriteString(`"`)
			qb.WriteString(s.col)
			qb.WriteString(`" = ?`)
			args = appendNamedArg(args, normalizeDriverArg(s.val))
		}
	}

	qb.WriteString(" WHERE ")
	b.builder.cond.writeSQL(qb)
	args = b.builder.cond.appendArgs(args)

	qb.WriteString(" RETURNING ")
	qb.WriteString(retSQL)
	qb.WriteString(";")

	querySQL := table.getUpdateSQL(qb)
	putQueryBuffer(qb)
	return querySQL, colMap, args, nil
}

func (b UpdateReturningBuilder[T]) Run(ctx context.Context, cache bool) ([]T, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	table := b.builder.table
	typ, isPtrModel := getModelType[T]()
	if table == nil {
		var err error
		table, err = b.builder.db.getTableInfo(typ)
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

	conn, err := b.builder.db.pool.Take(ctx)
	if err != nil {
		return nil, lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "UPDATE").
			Include("dema_expected", "connection from pool")
	}

	results, err := b.executeWithConn(ctx, conn, table, isPtrModel, cache)
	b.builder.db.pool.Put(conn)
	return results, err
}

func (b UpdateReturningBuilder[T]) executeWithConn(ctx context.Context, conn *pooledConn, table *tableInfo, isPtrModel bool, cache bool) ([]T, error) {
	scratch := getExecScratch()

	var querySQL string
	var colMap []*colInfo

	if b.builder.numSets <= 2 && !b.builder.hasRow && b.numFields == 0 {
		if eq, ok := b.builder.cond.(fastEqualCondition); ok {
			querySQL = table.getFastUpdateReturningEqualSQL(b.builder.numSets, b.builder.sets[0].col, b.builder.sets[1].col, eq.equalCol())
			if querySQL != "" {
				if b.builder.numSets == 1 {
					namedArgs := scratch.resetArgsCap(2)
					namedArgs[0] = driver.NamedValue{Ordinal: 1, Value: normalizeDriverArg(b.builder.sets[0].val)}
					namedArgs[1] = driver.NamedValue{Ordinal: 2, Value: eq.equalArg()}
				} else {
					namedArgs := scratch.resetArgsCap(3)
					namedArgs[0] = driver.NamedValue{Ordinal: 1, Value: normalizeDriverArg(b.builder.sets[0].val)}
					namedArgs[1] = driver.NamedValue{Ordinal: 2, Value: normalizeDriverArg(b.builder.sets[1].val)}
					namedArgs[2] = driver.NamedValue{Ordinal: 3, Value: eq.equalArg()}
				}
				colMap = nil
			}
		}
	}

	if querySQL == "" {
		var err error
		var args []driver.NamedValue
		querySQL, colMap, args, err = b.buildSQL(table, scratch.args)
		scratch.args = args
		if err != nil {
			putExecScratch(scratch)
			return nil, err
		}
	}

	rows, err := conn.queryRows(ctx, querySQL, cache, scratch.args)
	if err != nil {
		putExecScratch(scratch)
		return nil, lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "UPDATE").
			Include("dema_sql", formatErrSQL(querySQL)).
			Include("dema_expected", "valid SQL execution")
	}

	results, err := scanReturningRows[T](rows, table, colMap, isPtrModel, scratch, "UPDATE", querySQL)
	putExecScratch(scratch)
	return results, err
}

type DeleteReturningBuilder[T any] struct {
	builder   DeleteBuilder[T]
	col0      string
	cols      []string
	numFields uint8
}

func (b DeleteReturningBuilder[T]) Where(cond Condition) DeleteReturningBuilder[T] {
	b.builder = b.builder.Where(cond)
	return b
}

func (b DeleteReturningBuilder[T]) Returning(fields ...any) DeleteReturningBuilder[T] {
	if len(fields) == 0 {
		b.col0 = ""
		b.cols = nil
		b.numFields = 0
		return b
	}
	if len(fields) == 1 {
		col0 := extractReturningColName(fields[0])
		if col0 == "" || col0 == "*" {
			b.col0 = ""
			b.cols = nil
			b.numFields = 0
			return b
		}
		b.col0 = col0
		b.cols = nil
		b.numFields = 1
		return b
	}
	b.col0 = ""
	b.cols = collectReturningCols(fields)
	b.numFields = 2
	return b
}

func (b DeleteReturningBuilder[T]) SQL() (string, error) {
	table := b.builder.table
	if table == nil {
		typ, _ := getModelType[T]()
		var err error
		table, err = b.builder.db.getTableInfo(typ)
		if err != nil {
			return "", err
		}
	}
	scratch := getExecScratch()
	sql, _, args, err := b.buildSQL(table, scratch.args)
	scratch.args = args
	putExecScratch(scratch)
	return sql, err
}

func (b DeleteReturningBuilder[T]) buildSQL(table *tableInfo, args []driver.NamedValue) (string, []*colInfo, []driver.NamedValue, error) {
	if b.builder.cond == nil {
		return "", nil, args, lumo.WrapString("WHERE condition required for delete").
			Include("dema_table", table.name).
			Include("dema_operation", "DELETE").
			Include("dema_expected", "explicit WHERE condition")
	}

	colMap, retSQL, err := resolveReturningCols(table, b.numFields, b.col0, b.cols)
	if err != nil {
		return "", nil, args, err
	}

	qb := getQueryBuffer()
	qb.WriteString(`DELETE FROM "`)
	qb.WriteString(table.name)
	qb.WriteString(`" WHERE `)
	b.builder.cond.writeSQL(qb)
	args = b.builder.cond.appendArgs(args)
	qb.WriteString(` RETURNING `)
	qb.WriteString(retSQL)
	qb.WriteString(`;`)

	querySQL := table.getUpdateSQL(qb)
	putQueryBuffer(qb)
	return querySQL, colMap, args, nil
}

func (b DeleteReturningBuilder[T]) Run(ctx context.Context, cache bool) ([]T, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	table := b.builder.table
	typ, isPtrModel := getModelType[T]()
	if table == nil {
		var err error
		table, err = b.builder.db.getTableInfo(typ)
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

	conn, err := b.builder.db.pool.Take(ctx)
	if err != nil {
		return nil, lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "DELETE").
			Include("dema_expected", "connection from pool")
	}

	results, err := b.executeWithConn(ctx, conn, table, isPtrModel, cache)
	b.builder.db.pool.Put(conn)
	return results, err
}

func (b DeleteReturningBuilder[T]) executeWithConn(ctx context.Context, conn *pooledConn, table *tableInfo, isPtrModel bool, cache bool) ([]T, error) {
	scratch := getExecScratch()

	var querySQL string
	var colMap []*colInfo

	if eq, ok := b.builder.cond.(fastEqualCondition); ok {
		if col := table.findCol(eq.equalCol()); col != nil {
			switch b.numFields {
			case 0:
				querySQL = col.deleteReturningAllSQL
				colMap = nil
				scratch.args = appendNamedArg(scratch.args, eq.equalArg())
			case 1:
				if b.col0 == col.name {
					querySQL = col.deleteReturningSelfSQL
					colMap = col.singleColMap
					scratch.args = appendNamedArg(scratch.args, eq.equalArg())
				} else if retCol := table.findCol(b.col0); retCol != nil {
					querySQL = table.getFastDeleteReturningSQL(col, retCol)
					colMap = retCol.singleColMap
					scratch.args = appendNamedArg(scratch.args, eq.equalArg())
				}
			}
		}
	}

	if querySQL == "" {
		var err error
		var args []driver.NamedValue
		querySQL, colMap, args, err = b.buildSQL(table, scratch.args)
		scratch.args = args
		if err != nil {
			putExecScratch(scratch)
			return nil, err
		}
	}

	rows, err := conn.queryRows(ctx, querySQL, cache, scratch.args)
	if err != nil {
		putExecScratch(scratch)
		return nil, lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "DELETE").
			Include("dema_sql", formatErrSQL(querySQL)).
			Include("dema_expected", "valid SQL execution")
	}

	results, err := scanReturningRows[T](rows, table, colMap, isPtrModel, scratch, "DELETE", querySQL)
	putExecScratch(scratch)
	return results, err
}

type InsertBuilder[T any] struct {
	db         *DB
	table      *tableInfo
	single     T
	hasSingle  bool
	isPtrModel bool
	rows       []T
}

func (db *DB) InsertInto[T any](rows ...T) InsertBuilder[T] {
	typ, isPtr := getModelType[T]()
	var table *tableInfo
	if typ != nil {
		table = db.tableInfo(typ)
	}
	if len(rows) == 1 {
		return InsertBuilder[T]{
			db:         db,
			table:      table,
			single:     rows[0],
			hasSingle:  true,
			isPtrModel: isPtr,
		}
	}
	var r []T
	if len(rows) > 1 {
		r = make([]T, len(rows))
		copy(r, rows)
	}
	return InsertBuilder[T]{
		db:         db,
		table:      table,
		isPtrModel: isPtr,
		rows:       r,
	}
}

func (b InsertBuilder[T]) Values(rows ...T) InsertBuilder[T] {
	if len(rows) == 0 {
		return b
	}
	if b.hasSingle {
		b.rows = []T{b.single}
		b.hasSingle = false
		var zero T
		b.single = zero
	}
	b.rows = append(b.rows, rows...)
	return b
}

func (b InsertBuilder[T]) Returning(fields ...any) InsertReturningBuilder[T] {
	if len(fields) == 0 {
		return InsertReturningBuilder[T]{builder: b}
	}
	if len(fields) == 1 {
		col0 := extractReturningColName(fields[0])
		if col0 == "" || col0 == "*" {
			return InsertReturningBuilder[T]{builder: b}
		}
		return InsertReturningBuilder[T]{
			builder:   b,
			col0:      col0,
			numFields: 1,
		}
	}
	return InsertReturningBuilder[T]{
		builder:   b,
		cols:      collectReturningCols(fields),
		numFields: 2,
	}
}

func (b InsertBuilder[T]) Run(ctx context.Context, cache bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if b.hasSingle {
		table := b.table
		typ, isPtr := getModelType[T]()
		if table == nil {
			var err error
			table, err = b.db.getTableInfo(typ)
			if err != nil {
				return err
			}
		}
		var p unsafe.Pointer
		if isPtr {
			p = *(*unsafe.Pointer)(unsafe.Pointer(&b.single))
			if p == nil {
				return nil
			}
		} else {
			p = unsafe.Pointer(&b.single)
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
		conn, err := b.db.pool.Take(ctx)
		if err != nil {
			return lumo.WrapError(err).
				Include("dema_table", table.name).
				Include("dema_operation", "INSERT").
				Include("dema_expected", "connection from pool")
		}
		err = executeInsertSingle(ctx, conn, table, p, cache)
		b.db.pool.Put(conn)
		return err
	}
	if len(b.rows) == 0 {
		return nil
	}
	return b.db.Insert(ctx, b.rows, cache)
}

// RunBatch inserts all builder rows using one multi-row INSERT when every row
// has the same insert-column mask. Rows with mixed omitzero masks, default-only
// rows, or a single row fall back to per-row insertion.
func (b InsertBuilder[T]) RunBatch(ctx context.Context, cache bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if b.hasSingle {
		return b.Run(ctx, cache)
	}
	if len(b.rows) == 0 {
		return nil
	}

	table := b.table
	typ, _ := getModelType[T]()
	if table == nil {
		var err error
		table, err = b.db.getTableInfo(typ)
		if err != nil {
			return err
		}
	}

	_, _, rowVals, err := parseContextCacheAndRows([]any{b.rows})
	if err != nil || len(rowVals) == 0 {
		return err
	}

	conn, err := b.db.pool.Take(ctx)
	if err != nil {
		return lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "INSERT").
			Include("dema_expected", "connection from pool")
	}
	err = executeInsertRowValsBatch(ctx, conn, table, rowVals, cache)
	b.db.pool.Put(conn)
	return err
}

type InsertReturningBuilder[T any] struct {
	builder   InsertBuilder[T]
	col0      string
	cols      []string
	numFields uint8
}

func (b InsertReturningBuilder[T]) Values(rows ...T) InsertReturningBuilder[T] {
	b.builder = b.builder.Values(rows...)
	return b
}

func (b InsertReturningBuilder[T]) Returning(fields ...any) InsertReturningBuilder[T] {
	if len(fields) == 0 {
		b.col0 = ""
		b.cols = nil
		b.numFields = 0
		return b
	}
	if len(fields) == 1 {
		col0 := extractReturningColName(fields[0])
		if col0 == "" || col0 == "*" {
			b.col0 = ""
			b.cols = nil
			b.numFields = 0
			return b
		}
		b.col0 = col0
		b.cols = nil
		b.numFields = 1
		return b
	}
	b.col0 = ""
	b.cols = collectReturningCols(fields)
	b.numFields = 2
	return b
}

func (b InsertReturningBuilder[T]) SQL() (string, error) {
	table := b.builder.table
	typ, isPtrModel := getModelType[T]()
	if table == nil {
		var err error
		table, err = b.builder.db.getTableInfo(typ)
		if err != nil {
			return "", err
		}
	}
	if !b.builder.hasSingle && len(b.builder.rows) == 0 {
		return "", lumo.WrapString("no rows provided for INSERT RETURNING").
			Include("dema_table", table.name).
			Include("dema_operation", "INSERT").
			Include("dema_expected", "at least one row")
	}
	var row T
	if b.builder.hasSingle {
		row = b.builder.single
	} else {
		row = b.builder.rows[0]
	}
	scratch := getExecScratch()
	sql, _, args, err := b.buildSingleRowSQL(table, isPtrModel, row, scratch.args)
	scratch.args = args
	putExecScratch(scratch)
	return sql, err
}

func (b InsertReturningBuilder[T]) buildSingleRowSQL(table *tableInfo, isPtrModel bool, row T, args []driver.NamedValue) (string, []*colInfo, []driver.NamedValue, error) {
	colMap, retSQL, err := resolveReturningCols(table, b.numFields, b.col0, b.cols)
	if err != nil {
		return "", nil, args, err
	}

	var p unsafe.Pointer
	if isPtrModel {
		p = *(*unsafe.Pointer)(unsafe.Pointer(&row))
	} else {
		p = unsafe.Pointer(&row)
	}

	mask := table.getNonZeroColMask(p)
	qb := getQueryBuffer()
	qb.WriteString(`INSERT INTO "`)
	qb.WriteString(table.name)
	if mask == 0 {
		qb.WriteString(`" DEFAULT VALUES RETURNING `)
	} else {
		qb.WriteString(`" (`)
		first := true
		for i, col := range table.allCols {
			if (mask & (uint64(1) << i)) == 0 {
				continue
			}
			if !first {
				qb.WriteString(", ")
			}
			first = false
			qb.WriteString(`"`)
			qb.WriteString(col.name)
			qb.WriteString(`"`)
		}
		qb.WriteString(") VALUES (")
		first = true
		for i, col := range table.allCols {
			if (mask & (uint64(1) << i)) == 0 {
				continue
			}
			if !first {
				qb.WriteString(", ")
			}
			first = false
			qb.WriteString("?")
			val, err := col.extractValue(p)
			if err != nil {
				putQueryBuffer(qb)
				return "", nil, args, lumo.WrapError(err).
					Include("dema_table", table.name).
					Include("dema_column", col.name).
					Include("dema_operation", "INSERT").
					Include("dema_expected", "field value extraction")
			}
			args = appendNamedArg(args, val)
		}
		qb.WriteString(") RETURNING ")
	}
	qb.WriteString(retSQL)
	qb.WriteString(";")

	sql := table.getSelectSQL(qb.buf)
	putQueryBuffer(qb)
	return sql, colMap, args, nil
}

func (b InsertReturningBuilder[T]) Run(ctx context.Context, cache bool) ([]T, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !b.builder.hasSingle && len(b.builder.rows) == 0 {
		return nil, nil
	}

	table := b.builder.table
	typ, isPtrModel := getModelType[T]()
	if table == nil {
		var err error
		table, err = b.builder.db.getTableInfo(typ)
		if err != nil {
			return nil, err
		}
	}

	conn, err := b.builder.db.pool.Take(ctx)
	if err != nil {
		return nil, lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "INSERT").
			Include("dema_expected", "connection from pool")
	}

	results, err := b.executeWithConn(ctx, conn, table, isPtrModel, cache)
	b.builder.db.pool.Put(conn)
	return results, err
}

func (b InsertReturningBuilder[T]) executeWithConn(ctx context.Context, conn *pooledConn, table *tableInfo, isPtrModel bool, cache bool) ([]T, error) {
	n := 1
	if !b.builder.hasSingle {
		n = len(b.builder.rows)
	}
	results := make([]T, 0, n)

	scratch := getExecScratch()

	var colMap []*colInfo
	var useFastInsertPlan bool

	switch b.numFields {
	case 0:
		useFastInsertPlan = true
		colMap = nil
	case 1:
		if b.col0 == "" || b.col0 == "*" {
			useFastInsertPlan = true
			colMap = nil
		} else {
			col := table.colByName[b.col0]
			if col == nil {
				putExecScratch(scratch)
				return nil, lumo.WrapString("unknown column in RETURNING: %s", b.col0).
					Include("dema_table", table.name).
					Include("dema_operation", "RETURNING").
					Include("dema_expected", "valid table column")
			}
			colMap = col.singleColMap
		}
	default:
		var err error
		colMap, _, err = parseReturningColNames(table, b.cols)
		if err != nil {
			putExecScratch(scratch)
			return nil, err
		}
	}

	numCols := len(table.allCols)
	if len(colMap) > 0 {
		numCols = len(colMap)
	}
	dest := scratch.ensureDest(numCols)

	if b.builder.hasSingle {
		var err error
		results, err = executeInsertReturningRow(ctx, conn, table, isPtrModel, cache, useFastInsertPlan, b, scratch, colMap, dest, results, b.builder.single)
		putExecScratch(scratch)
		if err != nil {
			return nil, err
		}
		return results, nil
	}

	for _, row := range b.builder.rows {
		var err error
		results, err = executeInsertReturningRow(ctx, conn, table, isPtrModel, cache, useFastInsertPlan, b, scratch, colMap, dest, results, row)
		if err != nil {
			putExecScratch(scratch)
			return nil, err
		}
	}

	putExecScratch(scratch)
	return results, nil
}

func executeInsertReturningRow[T any](
	ctx context.Context,
	conn *pooledConn,
	table *tableInfo,
	isPtrModel bool,
	cache bool,
	useFastInsertPlan bool,
	b InsertReturningBuilder[T],
	scratch *execScratch,
	colMap []*colInfo,
	dest []driver.Value,
	results []T,
	row T,
) ([]T, error) {
	if table.onInsert != nil {
		rowPtr := reflect.New(table.typ)
		var p unsafe.Pointer
		if isPtrModel {
			p = *(*unsafe.Pointer)(unsafe.Pointer(&row))
		} else {
			p = unsafe.Pointer(&row)
		}
		copy(unsafe.Slice((*byte)(rowPtr.UnsafePointer()), table.typ.Size()), unsafe.Slice((*byte)(p), table.typ.Size()))
		if err := table.onInsert(rowPtr.Interface()); err != nil {
			return nil, lumo.WrapError(err).
				Include("dema_table", table.name).
				Include("dema_operation", "INSERT").
				Include("dema_expected", "onInsert hook validation")
		}
		if isPtrModel {
			row = rowPtr.Interface().(T)
		} else {
			row = rowPtr.Elem().Interface().(T)
		}
	}

	clear(scratch.args)
	scratch.args = scratch.args[:0]
	var sql string

	var p unsafe.Pointer
	if isPtrModel {
		p = *(*unsafe.Pointer)(unsafe.Pointer(&row))
	} else {
		p = unsafe.Pointer(&row)
	}
	if p == nil {
		return results, nil
	}

	if useFastInsertPlan {
		mask := table.getNonZeroColMask(p)
		var cols []*colInfo
		sql, cols = table.getInsertReturningPlan(mask)
		namedArgs := scratch.resetArgsCap(len(cols))
		for i, col := range cols {
			val, err := col.extractValue(p)
			if err != nil {
				return nil, lumo.WrapError(err).
					Include("dema_table", table.name).
					Include("dema_column", col.name).
					Include("dema_operation", "INSERT").
					Include("dema_expected", "field value extraction")
			}
			namedArgs[i] = driver.NamedValue{Ordinal: i + 1, Value: val}
		}
	} else {
		var err error
		var args []driver.NamedValue
		sql, _, args, err = b.buildSingleRowSQL(table, isPtrModel, row, scratch.args)
		scratch.args = args
		if err != nil {
			return nil, err
		}
	}

	rows, err := conn.queryRows(ctx, sql, cache, scratch.args)
	if err != nil {
		return nil, lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "INSERT").
			Include("dema_sql", formatErrSQL(sql)).
			Include("dema_expected", "row insertion")
	}

	for {
		err = rows.Next(dest)
		if err == io.EOF {
			break
		}
		if err != nil {
			_ = rows.Close()
			return nil, lumo.WrapError(err).
				Include("dema_table", table.name).
				Include("dema_operation", "INSERT").
				Include("dema_sql", formatErrSQL(sql)).
				Include("dema_expected", "clean row iteration")
		}

		if isPtrModel {
			elem := reflect.New(table.typ)
			ep := elem.UnsafePointer()
			var scanErr error
			if len(colMap) == 0 {
				scanErr = table.scanRowDirectVals(dest, ep)
			} else {
				scanErr = table.scanRowMappedVals(dest, colMap, ep)
			}
			if scanErr != nil {
				_ = rows.Close()
				return nil, lumo.WrapError(scanErr).
					Include("dema_table", table.name).
					Include("dema_operation", "INSERT").
					Include("dema_sql", formatErrSQL(sql)).
					Include("dema_expected", "row scan into struct fields")
			}
			results = append(results, elem.Interface().(T))
		} else {
			idx := len(results)
			if idx == cap(results) {
				newCap := cap(results) * 2
				if newCap == 0 {
					newCap = 1
				}
				newRes := make([]T, len(results), newCap)
				copy(newRes, results)
				results = newRes
			}
			results = results[:idx+1]
			rowPtr := unsafe.Pointer(&results[idx])
			var scanErr error
			if len(colMap) == 0 {
				scanErr = table.scanRowDirectVals(dest, rowPtr)
			} else {
				scanErr = table.scanRowMappedVals(dest, colMap, rowPtr)
			}
			if scanErr != nil {
				_ = rows.Close()
				return nil, lumo.WrapError(scanErr).
					Include("dema_table", table.name).
					Include("dema_operation", "INSERT").
					Include("dema_sql", formatErrSQL(sql)).
					Include("dema_expected", "row scan into struct fields")
			}
		}
	}

	if err := rows.Close(); err != nil {
		return nil, lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "INSERT").
			Include("dema_sql", formatErrSQL(sql)).
			Include("dema_expected", "clean result closing")
	}
	return results, nil
}

func Insert[T any](args ...any) InsertBuilder[T] {
	var db *DB
	var rows []T
	var single T
	var hasSingle bool
	firstRow := true
	for _, arg := range args {
		if arg == nil {
			continue
		}
		switch a := arg.(type) {
		case *DB:
			db = a
		case T:
			if firstRow {
				single = a
				hasSingle = true
				firstRow = false
			} else {
				if hasSingle {
					rows = []T{single}
					hasSingle = false
					var zero T
					single = zero
				}
				rows = append(rows, a)
			}
		case []T:
			if hasSingle {
				rows = []T{single}
				hasSingle = false
				var zero T
				single = zero
			}
			rows = append(rows, a...)
		}
	}

	var table *tableInfo
	typ, isPtr := getModelType[T]()
	if db != nil && typ != nil {
		table = db.tableInfo(typ)
	}

	return InsertBuilder[T]{
		db:         db,
		table:      table,
		single:     single,
		hasSingle:  hasSingle,
		isPtrModel: isPtr,
		rows:       rows,
	}
}
