package dema

import (
	"context"
	"database/sql/driver"
	"reflect"
	"unsafe"

	"github.com/amatsagu/lumo"
)

type setClause struct {
	val any
	col string
}

type UpdateBuilder[T any] struct {
	cond    Condition
	row     T
	db      *DB
	table   *tableInfo
	sets    [4]setClause
	extra   []setClause
	numSets uint8
	hasRow  bool
}

func (db *DB) Update[T any](rows ...T) UpdateBuilder[T] {
	typ, _ := getModelType[T]()
	var table *tableInfo
	if typ != nil {
		table = db.tableInfo(typ)
	}
	b := UpdateBuilder[T]{
		db:    db,
		table: table,
	}
	if len(rows) > 0 {
		b.hasRow = true
		b.row = rows[0]
	}
	return b
}

func (b UpdateBuilder[T]) Set[V any](field Field[T, V], val V) UpdateBuilder[T] {
	s := setClause{col: field.Name, val: val}
	if b.numSets < 4 {
		b.sets[b.numSets] = s
	} else {
		b.extra = append(b.extra, s)
	}
	b.numSets++
	return b
}

func (b UpdateBuilder[T]) Where(cond Condition) UpdateBuilder[T] {
	b.cond = cond
	return b
}

func (b UpdateBuilder[T]) Row(row T) UpdateBuilder[T] {
	b.hasRow = true
	b.row = row
	return b
}

func (b UpdateBuilder[T]) Returning(fields ...any) UpdateReturningBuilder[T] {
	if len(fields) == 0 {
		return UpdateReturningBuilder[T]{builder: b}
	}
	if len(fields) == 1 {
		col0 := extractReturningColName(fields[0])
		if col0 == "" || col0 == "*" {
			return UpdateReturningBuilder[T]{builder: b}
		}
		return UpdateReturningBuilder[T]{
			builder:   b,
			col0:      col0,
			numFields: 1,
		}
	}
	return UpdateReturningBuilder[T]{
		builder:   b,
		cols:      collectReturningCols(fields),
		numFields: 2,
	}
}

func (b UpdateBuilder[T]) Run(ctx context.Context, cache bool) error {
	if ctx == nil {
		ctx = context.Background()
	}

	table := b.table
	if table == nil {
		typ, _ := getModelType[T]()
		var err error
		table, err = b.db.getTableInfo(typ)
		if err != nil {
			return err
		}
	}

	conn, err := b.db.pool.Take(ctx)
	if err != nil {
		return lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "UPDATE").
			Include("dema_expected", "connection from pool")
	}

	err = b.executeWithConn(ctx, conn, table, cache)
	b.db.pool.Put(conn)
	return err
}

func (b UpdateBuilder[T]) executeWithConn(ctx context.Context, conn *pooledConn, table *tableInfo, cache bool) error {
	if b.hasRow {
		if table.onUpdate != nil {
			rowCopy := b.row
			if err := table.onUpdate(&rowCopy); err != nil {
				return lumo.WrapError(err).
					Include("dema_table", table.name).
					Include("dema_operation", "UPDATE").
					Include("dema_expected", "onUpdate hook validation")
			}
			b.row = rowCopy
		}
		return executeUpdateRow(ctx, conn, table, b.row, cache)
	}

	if b.numSets == 0 {
		return lumo.WrapString("no fields specified for update (call Set or pass row)").
			Include("dema_table", table.name).
			Include("dema_operation", "UPDATE").
			Include("dema_expected", "at least one field to update")
	}

	if b.cond == nil {
		return lumo.WrapString("update requires a WHERE condition to prevent accidental full-table updates").
			Include("dema_table", table.name).
			Include("dema_operation", "UPDATE").
			Include("dema_expected", "explicit WHERE condition")
	}

	if table.onUpdate != nil {
		if err := table.onUpdate(nil); err != nil {
			return lumo.WrapError(err).
				Include("dema_table", table.name).
				Include("dema_operation", "UPDATE").
				Include("dema_expected", "onUpdate hook validation")
		}
	}

	scratch := getExecScratch()

	if b.numSets <= 2 {
		if eq, ok := b.cond.(fastEqualCondition); ok {
			if sql := table.getFastUpdateEqualSQL(b.numSets, b.sets[0].col, b.sets[1].col, eq.equalCol()); sql != "" {
				if b.numSets == 1 {
					namedArgs := scratch.resetArgsCap(2)
					namedArgs[0] = driver.NamedValue{Ordinal: 1, Value: normalizeDriverArg(b.sets[0].val)}
					namedArgs[1] = driver.NamedValue{Ordinal: 2, Value: eq.equalArg()}
				} else {
					namedArgs := scratch.resetArgsCap(3)
					namedArgs[0] = driver.NamedValue{Ordinal: 1, Value: normalizeDriverArg(b.sets[0].val)}
					namedArgs[1] = driver.NamedValue{Ordinal: 2, Value: normalizeDriverArg(b.sets[1].val)}
					namedArgs[2] = driver.NamedValue{Ordinal: 3, Value: eq.equalArg()}
				}
				err := conn.execSingle(ctx, sql, cache, scratch.args)
				putExecScratch(scratch)
				if err != nil {
					return lumo.WrapError(err).
						Include("dema_table", table.name).
						Include("dema_operation", "UPDATE").
						Include("dema_sql", formatErrSQL(sql)).
						Include("dema_expected", "valid SQL execution")
				}
				return nil
			}
		}
	}

	qb := getQueryBuffer()
	qb.WriteString(`UPDATE "`)
	qb.WriteString(table.name)
	qb.WriteString(`" SET `)
	for i := uint8(0); i < b.numSets; i++ {
		if i > 0 {
			qb.WriteString(", ")
		}
		var s setClause
		if i < 4 {
			s = b.sets[i]
		} else {
			s = b.extra[i-4]
		}
		qb.WriteString(`"`)
		qb.WriteString(s.col)
		qb.WriteString(`" = ?`)
		scratch.args = appendNamedArg(scratch.args, normalizeDriverArg(s.val))
	}

	qb.WriteString(" WHERE ")
	b.cond.writeSQL(qb)
	scratch.args = b.cond.appendArgs(scratch.args)
	qb.WriteString(";")

	querySQL := table.getUpdateSQL(qb)
	putQueryBuffer(qb)

	err := conn.execSingle(ctx, querySQL, cache, scratch.args)
	putExecScratch(scratch)

	if err != nil {
		return lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "UPDATE").
			Include("dema_sql", formatErrSQL(querySQL)).
			Include("dema_expected", "valid SQL execution")
	}
	return nil
}

func (db *DB) UpdateRow(args ...any) error {
	if len(args) == 0 {
		return lumo.WrapString("no struct row provided to UpdateRow").
			Include("dema_operation", "UPDATE").
			Include("dema_expected", "model struct instance")
	}

	ctx := context.Background()
	var row any
	if len(args) == 1 {
		row = args[0]
	} else if len(args) == 2 {
		if c, ok := args[0].(context.Context); ok {
			if c != nil {
				ctx = c
			}
			row = args[1]
		}
	}

	if row != nil {
		if p, typ, ok := extractSingleRow(row); ok {
			table, err := db.getTableInfo(typ)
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
			conn, err := db.pool.Take(ctx)
			if err != nil {
				return lumo.WrapError(err).
					Include("dema_table", table.name).
					Include("dema_operation", "UPDATE").
					Include("dema_expected", "connection from pool")
			}
			err = executeUpdateRowSingle(ctx, conn, table, p, true)
			db.pool.Put(conn)
			return err
		}
	}

	var rowVal reflect.Value
	var foundRow bool
	for _, arg := range args {
		if arg == nil {
			continue
		}
		if c, ok := arg.(context.Context); ok && c != nil {
			ctx = c
			continue
		}
		v := reflect.ValueOf(arg)
		if v.Kind() == reflect.Pointer {
			v = v.Elem()
		}
		if v.Kind() == reflect.Struct {
			rowVal = v
			foundRow = true
		}
	}

	if !foundRow {
		return lumo.WrapString("no struct row provided to UpdateRow").
			Include("dema_operation", "UPDATE").
			Include("dema_expected", "model struct instance")
	}

	typ := rowVal.Type()
	table, err := db.getTableInfo(typ)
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

	conn, err := db.pool.Take(ctx)
	if err != nil {
		return lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "UPDATE").
			Include("dema_expected", "connection from pool")
	}

	err = executeUpdateRowVal(ctx, conn, table, rowVal, true)
	db.pool.Put(conn)
	return err
}

func executeUpdateRow[T any](ctx context.Context, conn *pooledConn, table *tableInfo, row T, cache bool) error {
	return executeUpdateRowSingle(ctx, conn, table, unsafe.Pointer(&row), cache)
}

func executeUpdateRowVal(ctx context.Context, conn *pooledConn, table *tableInfo, rowVal reflect.Value, cache bool) error {
	if !rowVal.CanAddr() {
		addr := reflect.New(rowVal.Type()).Elem()
		addr.Set(rowVal)
		rowVal = addr
	}
	return executeUpdateRowSingle(ctx, conn, table, rowVal.Addr().UnsafePointer(), cache)
}

func executeUpdateRowSingle(ctx context.Context, conn *pooledConn, table *tableInfo, p unsafe.Pointer, cache bool) error {
	if len(table.pkCols) == 0 {
		return lumo.WrapString("update requires model with primary key field marked with 'pk' tag").
			Include("dema_table", table.name).
			Include("dema_operation", "UPDATE").
			Include("dema_expected", "primary key definition")
	}

	mask := table.getNonZeroColMask(p)
	sql, cols := table.getUpdateRowPlan(mask)
	if sql == "" || len(cols) == 0 {
		return nil
	}

	scratch := getExecScratch()
	namedArgs := scratch.resetArgsCap(len(cols))

	for i, col := range cols {
		val, err := col.extractValue(p)
		if err != nil {
			putExecScratch(scratch)
			return lumo.WrapError(err).
				Include("dema_table", table.name).
				Include("dema_column", col.name).
				Include("dema_operation", "UPDATE").
				Include("dema_expected", "field value extraction")
		}
		namedArgs[i] = driver.NamedValue{Ordinal: i + 1, Value: val}
	}

	err := conn.execSingle(ctx, sql, cache, namedArgs)
	putExecScratch(scratch)

	if err != nil {
		return lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "UPDATE").
			Include("dema_sql", formatErrSQL(sql)).
			Include("dema_expected", "row update")
	}
	return nil
}

func Update(args ...any) error {
	for i, arg := range args {
		if db, ok := arg.(*DB); ok {
			remaining := append(append([]any(nil), args[:i]...), args[i+1:]...)
			return db.UpdateRow(remaining...)
		}
	}
	return lumo.WrapString("no *DB provided to Update").
		Include("dema_operation", "UPDATE").
		Include("dema_expected", "*DB instance")
}
