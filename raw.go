package dema

import (
	"context"
	"io"
	"reflect"
	"unsafe"

	"github.com/amatsagu/lumo"
)

// Executes a raw SQL query and scans results into a slice of model struct T or primitive type T.
func (db *DB) RawQuery[T any](ctx context.Context, sql string, cache bool, args ...any) ([]T, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	typ, _ := getModelType[T]()
	if isScalarType(typ) {
		conn, err := db.pool.Take(ctx)
		if err != nil {
			return nil, lumo.WrapError(err).
				Include("dema_operation", "RAW_QUERY").
				Include("dema_sql", formatErrSQL(sql)).
				Include("dema_expected", "connection from pool")
		}
		res, err := executeRawQueryScalar[T](ctx, conn, sql, cache, args...)
		db.pool.Put(conn)
		return res, err
	}

	table, err := db.getTableInfo(typ)
	if err != nil {
		return nil, err
	}

	conn, err := db.pool.Take(ctx)
	if err != nil {
		return nil, lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "RAW_QUERY").
			Include("dema_sql", formatErrSQL(sql)).
			Include("dema_expected", "connection from pool")
	}
	res, err := executeRawQuery[T](ctx, conn, table, sql, cache, args...)
	db.pool.Put(conn)
	return res, err
}

func executeRawQueryScalar[T any](ctx context.Context, conn *pooledConn, sql string, cache bool, args ...any) ([]T, error) {
	scratch := getExecScratch()
	for _, arg := range args {
		scratch.args = appendNamedArg(scratch.args, encodeDriverValue(arg))
	}

	rows, err := conn.queryRows(ctx, sql, cache, scratch.args)
	if err != nil {
		putExecScratch(scratch)
		return nil, lumo.WrapError(err).
			Include("dema_operation", "RAW_QUERY").
			Include("dema_sql", formatErrSQL(sql)).
			Include("dema_expected", "valid SQL query execution")
	}

	cols := rows.Columns()
	if len(cols) == 0 {
		closeErr := rows.Close()
		putExecScratch(scratch)
		if closeErr != nil {
			return nil, lumo.WrapError(closeErr).
				Include("dema_operation", "RAW_QUERY").
				Include("dema_sql", formatErrSQL(sql)).
				Include("dema_expected", "clean result closing")
		}
		return nil, nil
	}

	dest := scratch.ensureDest(len(cols))
	err = rows.Next(dest)
	if err == io.EOF {
		closeErr := rows.Close()
		putExecScratch(scratch)
		if closeErr != nil {
			return nil, lumo.WrapError(closeErr).
				Include("dema_operation", "RAW_QUERY").
				Include("dema_sql", formatErrSQL(sql)).
				Include("dema_expected", "clean result closing")
		}
		return nil, nil
	}
	if err != nil {
		_ = rows.Close()
		putExecScratch(scratch)
		return nil, lumo.WrapError(err).
			Include("dema_operation", "RAW_QUERY").
			Include("dema_sql", formatErrSQL(sql)).
			Include("dema_expected", "clean row iteration")
	}

	results := make([]T, 0, 16)
	for {
		val, scanErr := scanScalar[T](dest[0])
		if scanErr != nil {
			_ = rows.Close()
			putExecScratch(scratch)
			return nil, lumo.WrapError(scanErr).
				Include("dema_operation", "RAW_QUERY").
				Include("dema_sql", formatErrSQL(sql)).
				Include("dema_expected", "scalar value scan")
		}
		results = append(results, val)

		err = rows.Next(dest)
		if err == io.EOF {
			break
		}
		if err != nil {
			_ = rows.Close()
			putExecScratch(scratch)
			return nil, lumo.WrapError(err).
				Include("dema_operation", "RAW_QUERY").
				Include("dema_sql", formatErrSQL(sql)).
				Include("dema_expected", "clean row iteration")
		}
	}

	closeErr := rows.Close()
	putExecScratch(scratch)
	if closeErr != nil {
		return nil, lumo.WrapError(closeErr).
			Include("dema_operation", "RAW_QUERY").
			Include("dema_sql", formatErrSQL(sql)).
			Include("dema_expected", "clean result closing")
	}
	return results, nil
}

func executeRawQuery[T any](ctx context.Context, conn *pooledConn, table *tableInfo, sql string, cache bool, args ...any) ([]T, error) {
	scratch := getExecScratch()
	for _, arg := range args {
		scratch.args = appendNamedArg(scratch.args, encodeDriverValue(arg))
	}

	rows, err := conn.queryRows(ctx, sql, cache, scratch.args)
	if err != nil {
		putExecScratch(scratch)
		return nil, lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "RAW_QUERY").
			Include("dema_sql", formatErrSQL(sql)).
			Include("dema_expected", "valid SQL query execution")
	}

	cols := rows.Columns()
	if len(cols) == 0 {
		closeErr := rows.Close()
		putExecScratch(scratch)
		if closeErr != nil {
			return nil, lumo.WrapError(closeErr).
				Include("dema_table", table.name).
				Include("dema_operation", "RAW_QUERY").
				Include("dema_sql", formatErrSQL(sql)).
				Include("dema_expected", "clean result closing")
		}
		return nil, nil
	}

	colMap := table.getRawColMap(sql, cols, cache)
	dest := scratch.ensureDest(len(cols))

	err = rows.Next(dest)
	if err == io.EOF {
		closeErr := rows.Close()
		putExecScratch(scratch)
		if closeErr != nil {
			return nil, lumo.WrapError(closeErr).
				Include("dema_table", table.name).
				Include("dema_operation", "RAW_QUERY").
				Include("dema_sql", formatErrSQL(sql)).
				Include("dema_expected", "clean result closing")
		}
		return nil, nil
	}
	if err != nil {
		_ = rows.Close()
		putExecScratch(scratch)
		return nil, lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "RAW_QUERY").
			Include("dema_sql", formatErrSQL(sql)).
			Include("dema_expected", "clean row iteration")
	}

	_, isPtrModel := getModelType[T]()
	results := make([]T, 0, 16)

	for {
		if isPtrModel {
			elem := reflect.New(table.typ)
			if err := table.scanRowMappedVals(dest, colMap, elem.UnsafePointer()); err != nil {
				_ = rows.Close()
				putExecScratch(scratch)
				return nil, lumo.WrapError(err).
					Include("dema_table", table.name).
					Include("dema_operation", "RAW_QUERY").
					Include("dema_sql", formatErrSQL(sql)).
					Include("dema_expected", "row scan into struct fields")
			}
			results = append(results, elem.Interface().(T))
		} else {
			idx := len(results)
			if idx == cap(results) {
				newCap := cap(results) * 2
				if newCap == 0 {
					newCap = 4
				}
				newRes := make([]T, len(results), newCap)
				copy(newRes, results)
				results = newRes
			}
			results = results[:idx+1]
			if err := table.scanRowMappedVals(dest, colMap, unsafe.Pointer(&results[idx])); err != nil {
				_ = rows.Close()
				putExecScratch(scratch)
				return nil, lumo.WrapError(err).
					Include("dema_table", table.name).
					Include("dema_operation", "RAW_QUERY").
					Include("dema_sql", formatErrSQL(sql)).
					Include("dema_expected", "row scan into struct fields")
			}
		}

		err = rows.Next(dest)
		if err == io.EOF {
			break
		}
		if err != nil {
			_ = rows.Close()
			putExecScratch(scratch)
			return nil, lumo.WrapError(err).
				Include("dema_table", table.name).
				Include("dema_operation", "RAW_QUERY").
				Include("dema_sql", formatErrSQL(sql)).
				Include("dema_expected", "clean row iteration")
		}
	}

	closeErr := rows.Close()
	putExecScratch(scratch)
	if closeErr != nil {
		return nil, lumo.WrapError(closeErr).
			Include("dema_table", table.name).
			Include("dema_operation", "RAW_QUERY").
			Include("dema_sql", formatErrSQL(sql)).
			Include("dema_expected", "clean result closing")
	}
	return results, nil
}

// Executes a raw SQL statement without result scanning.
func (db *DB) RawExecute(ctx context.Context, sql string, cache bool, args ...any) error {
	if ctx == nil {
		ctx = context.Background()
	}

	conn, err := db.pool.Take(ctx)
	if err != nil {
		return lumo.WrapError(err).
			Include("dema_operation", "RAW_EXECUTE").
			Include("dema_sql", formatErrSQL(sql)).
			Include("dema_expected", "connection from pool")
	}

	err = executeRawExecute(ctx, conn, sql, cache, args...)
	db.pool.Put(conn)
	return err
}

func executeRawExecute(ctx context.Context, conn *pooledConn, sql string, cache bool, args ...any) error {
	scratch := getExecScratch()
	for _, arg := range args {
		scratch.args = appendNamedArg(scratch.args, encodeDriverValue(arg))
	}

	err := conn.execRaw(ctx, sql, cache, scratch.args)
	putExecScratch(scratch)

	if err != nil {
		return lumo.WrapError(err).
			Include("dema_operation", "RAW_EXECUTE").
			Include("dema_sql", formatErrSQL(sql)).
			Include("dema_expected", "valid SQL execution")
	}
	return nil
}
