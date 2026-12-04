package dema

import (
	"context"
	"database/sql/driver"
	"reflect"
	"unsafe"

	"github.com/amatsagu/lumo"
)

func extractSingleRow(arg any) (unsafe.Pointer, reflect.Type, bool) {
	if arg == nil {
		return nil, nil, false
	}
	typ := reflect.TypeOf(arg)
	if typ == nil {
		return nil, nil, false
	}
	kind := typ.Kind()
	if kind == reflect.Pointer {
		elem := typ.Elem()
		if elem.Kind() != reflect.Struct {
			return nil, nil, false
		}
		e := (*[2]unsafe.Pointer)(unsafe.Pointer(&arg))
		if e[1] == nil {
			return nil, nil, false
		}
		return e[1], elem, true
	}
	if kind == reflect.Struct {
		e := (*[2]unsafe.Pointer)(unsafe.Pointer(&arg))
		return e[1], typ, true
	}
	return nil, nil, false
}

// Persists one or more model rows into the database.
func (db *DB) Insert(args ...any) error {
	if len(args) == 0 {
		return nil
	}
	var ctx context.Context
	cache := true
	var row any
	singleCandidate := true
	for _, arg := range args {
		if arg == nil {
			continue
		}
		switch a := arg.(type) {
		case context.Context:
			ctx = a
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
	if ctx == nil {
		ctx = context.Background()
	}

	if row != nil && singleCandidate {
		if p, typ, ok := extractSingleRow(row); ok {
			table, err := db.getTableInfo(typ)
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
			conn, err := db.pool.Take(ctx)
			if err != nil {
				return lumo.WrapError(err).
					Include("dema_table", table.name).
					Include("dema_operation", "INSERT").
					Include("dema_expected", "connection from pool")
			}
			err = executeInsertSingle(ctx, conn, table, p, cache)
			db.pool.Put(conn)
			return err
		}
	}

	parsedCtx, parsedCache, rowVals, err := parseContextCacheAndRows(args)
	if err != nil || len(rowVals) == 0 {
		return err
	}
	ctx = parsedCtx
	cache = parsedCache

	typ := rowVals[0].Type()
	table, err := db.getTableInfo(typ)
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

	conn, err := db.pool.Take(ctx)
	if err != nil {
		return lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "INSERT").
			Include("dema_expected", "connection from pool")
	}
	err = executeInsertRowVals(ctx, conn, table, rowVals, cache)
	db.pool.Put(conn)
	return err
}

func parseContextCacheAndRows(args []any) (context.Context, bool, []reflect.Value, error) {
	ctx := context.Background()
	cache := true
	if len(args) == 0 {
		return ctx, cache, nil, nil
	}

	var rowVals []reflect.Value
	for _, arg := range args {
		if arg == nil {
			continue
		}
		switch a := arg.(type) {
		case context.Context:
			if a != nil {
				ctx = a
			}
		case bool:
			cache = a
		default:
			v := reflect.ValueOf(arg)
			if v.Kind() == reflect.Slice {
				for j := 0; j < v.Len(); j++ {
					elem := v.Index(j)
					if elem.Kind() == reflect.Pointer {
						elem = elem.Elem()
					}
					if elem.Kind() == reflect.Struct {
						rowVals = append(rowVals, elem)
					}
				}
			} else {
				if v.Kind() == reflect.Pointer {
					v = v.Elem()
				}
				if v.Kind() == reflect.Struct {
					rowVals = append(rowVals, v)
				}
			}
		}
	}

	return ctx, cache, rowVals, nil
}

func parseContextAndRows(args []any) (context.Context, []reflect.Value, error) {
	ctx, _, rows, err := parseContextCacheAndRows(args)
	return ctx, rows, err
}

func executeInsertSingle(ctx context.Context, conn *pooledConn, table *tableInfo, p unsafe.Pointer, cache bool) error {
	scratch := getExecScratch()
	err := executeInsertSingleWithScratch(ctx, conn, table, p, cache, scratch)
	putExecScratch(scratch)
	return err
}

func executeInsertSingleWithScratch(ctx context.Context, conn *pooledConn, table *tableInfo, p unsafe.Pointer, cache bool, scratch *execScratch) error {
	mask := table.getNonZeroColMask(p)
	sql, cols := table.getInsertPlan(mask)

	namedArgs := scratch.resetArgsCap(len(cols))
	for i, col := range cols {
		val, err := col.extractValue(p)
		if err != nil {
			return lumo.WrapError(err).
				Include("dema_table", table.name).
				Include("dema_column", col.name).
				Include("dema_operation", "INSERT").
				Include("dema_expected", "field value extraction")
		}
		namedArgs[i] = driver.NamedValue{Ordinal: i + 1, Value: val}
	}

	if err := conn.execSingle(ctx, sql, cache, namedArgs); err != nil {
		return lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "INSERT").
			Include("dema_sql", formatErrSQL(sql)).
			Include("dema_expected", "row insertion")
	}
	return nil
}

func executeInsertRowVals(ctx context.Context, conn *pooledConn, table *tableInfo, rows []reflect.Value, cache bool) error {
	scratch := getExecScratch()
	for i := range rows {
		rowVal := rows[i]
		if !rowVal.CanAddr() {
			addr := reflect.New(rowVal.Type()).Elem()
			addr.Set(rowVal)
			rowVal = addr
		}
		p := rowVal.Addr().UnsafePointer()
		if err := executeInsertSingleWithScratch(ctx, conn, table, p, cache, scratch); err != nil {
			putExecScratch(scratch)
			return err
		}
	}
	putExecScratch(scratch)
	return nil
}

const maxInsertBatchArgs = 30000

func executeInsertRowValsBatch(ctx context.Context, conn *pooledConn, table *tableInfo, rows []reflect.Value, cache bool) error {
	if len(rows) == 0 {
		return nil
	}

	for i := range rows {
		if table.onInsert != nil {
			rowPtr := reflect.New(table.typ)
			rowPtr.Elem().Set(rows[i])
			if err := table.onInsert(rowPtr.Interface()); err != nil {
				return lumo.WrapError(err).
					Include("dema_table", table.name).
					Include("dema_operation", "INSERT").
					Include("dema_expected", "onInsert hook validation")
			}
			rows[i] = rowPtr.Elem()
		}
		if !rows[i].CanAddr() {
			addr := reflect.New(rows[i].Type()).Elem()
			addr.Set(rows[i])
			rows[i] = addr
		}
	}

	if len(rows) == 1 {
		return executeInsertSingle(ctx, conn, table, rows[0].Addr().UnsafePointer(), cache)
	}

	mask := table.getNonZeroColMask(rows[0].Addr().UnsafePointer())
	for i := 1; i < len(rows); i++ {
		if table.getNonZeroColMask(rows[i].Addr().UnsafePointer()) != mask {
			return executeInsertRowVals(ctx, conn, table, rows, cache)
		}
	}
	if mask == 0 {
		return executeInsertRowVals(ctx, conn, table, rows, cache)
	}

	_, cols := table.getInsertPlan(mask)
	if len(cols) == 0 {
		return executeInsertRowVals(ctx, conn, table, rows, cache)
	}
	maxRows := maxInsertBatchArgs / len(cols)
	if maxRows < 1 {
		maxRows = 1
	}

	scratch := getExecScratch()
	defer putExecScratch(scratch)

	for start := 0; start < len(rows); start += maxRows {
		end := min(start+maxRows, len(rows))
		chunk := rows[start:end]
		sql, _ := table.getInsertBatchPlan(mask, len(chunk))
		if sql == "" {
			return executeInsertRowVals(ctx, conn, table, rows, cache)
		}

		args := scratch.args[:0]
		for i := range chunk {
			p := chunk[i].Addr().UnsafePointer()
			for _, col := range cols {
				val, err := col.extractValue(p)
				if err != nil {
					return lumo.WrapError(err).
						Include("dema_table", table.name).
						Include("dema_column", col.name).
						Include("dema_operation", "INSERT").
						Include("dema_expected", "batch field value extraction")
				}
				args = appendNamedArg(args, val)
			}
		}
		scratch.args = args

		if err := conn.execSingle(ctx, sql, cache, args); err != nil {
			return lumo.WrapError(err).
				Include("dema_table", table.name).
				Include("dema_operation", "INSERT").
				Include("dema_sql", formatErrSQL(sql)).
				Include("dema_expected", "batch row insertion")
		}
	}
	return nil
}

// Persists rows or updates non-primary-key fields on conflict with primary keys.
func (db *DB) Upsert(args ...any) error {
	if len(args) == 0 {
		return nil
	}
	var ctx context.Context
	cache := true
	var row any
	singleCandidate := true
	for _, arg := range args {
		if arg == nil {
			continue
		}
		switch a := arg.(type) {
		case context.Context:
			ctx = a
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
	if ctx == nil {
		ctx = context.Background()
	}

	if row != nil && singleCandidate {
		if p, typ, ok := extractSingleRow(row); ok {
			table, err := db.getTableInfo(typ)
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
			conn, err := db.pool.Take(ctx)
			if err != nil {
				return lumo.WrapError(err).
					Include("dema_table", table.name).
					Include("dema_operation", "UPSERT").
					Include("dema_expected", "connection from pool")
			}
			err = executeUpsertSingle(ctx, conn, table, p, cache)
			db.pool.Put(conn)
			return err
		}
	}

	parsedCtx, parsedCache, rowVals, err := parseContextCacheAndRows(args)
	if err != nil || len(rowVals) == 0 {
		return err
	}
	ctx = parsedCtx
	cache = parsedCache

	typ := rowVals[0].Type()
	table, err := db.getTableInfo(typ)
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

	conn, err := db.pool.Take(ctx)
	if err != nil {
		return lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "UPSERT").
			Include("dema_expected", "connection from pool")
	}
	err = executeUpsertRowVals(ctx, conn, table, rowVals, cache)
	db.pool.Put(conn)
	return err
}

func executeUpsertSingle(ctx context.Context, conn *pooledConn, table *tableInfo, p unsafe.Pointer, cache bool) error {
	scratch := getExecScratch()
	err := executeUpsertSingleWithScratch(ctx, conn, table, p, cache, scratch)
	putExecScratch(scratch)
	return err
}

func executeUpsertSingleWithScratch(ctx context.Context, conn *pooledConn, table *tableInfo, p unsafe.Pointer, cache bool, scratch *execScratch) error {
	mask := table.getNonZeroColMask(p)
	sql, cols := table.getUpsertPlan(mask)
	if len(cols) == 0 {
		return nil
	}

	namedArgs := scratch.resetArgsCap(len(cols))
	for i, col := range cols {
		val, err := col.extractValue(p)
		if err != nil {
			return lumo.WrapError(err).
				Include("dema_table", table.name).
				Include("dema_column", col.name).
				Include("dema_operation", "UPSERT").
				Include("dema_expected", "field value extraction")
		}
		namedArgs[i] = driver.NamedValue{Ordinal: i + 1, Value: val}
	}

	if err := conn.execSingle(ctx, sql, cache, namedArgs); err != nil {
		return lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "UPSERT").
			Include("dema_sql", formatErrSQL(sql)).
			Include("dema_expected", "row upsert")
	}
	return nil
}

func executeUpsertRowVals(ctx context.Context, conn *pooledConn, table *tableInfo, rows []reflect.Value, cache bool) error {
	scratch := getExecScratch()
	for i := range rows {
		rowVal := rows[i]
		if !rowVal.CanAddr() {
			addr := reflect.New(rowVal.Type()).Elem()
			addr.Set(rowVal)
			rowVal = addr
		}
		p := rowVal.Addr().UnsafePointer()
		if err := executeUpsertSingleWithScratch(ctx, conn, table, p, cache, scratch); err != nil {
			putExecScratch(scratch)
			return err
		}
	}
	putExecScratch(scratch)
	return nil
}
