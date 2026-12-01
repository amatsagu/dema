package dema

import (
	"context"
	"database/sql/driver"
	"io"
	"reflect"

	"github.com/amatsagu/lumo"
)

type CountBuilder[T any] struct {
	db     *DB
	table  *tableInfo
	cond   Condition
	column string
	limit  int
	offset int
	hasLim bool
	hasOff bool
}

func extractCountColumn(field []any) string {
	if len(field) == 0 || field[0] == nil {
		return ""
	}
	switch f := field[0].(type) {
	case string:
		if f == "*" {
			return ""
		}
		return f
	case interface{ ColumnName() string }:
		return f.ColumnName()
	case interface{ String() string }:
		s := f.String()
		if s == "*" {
			return ""
		}
		return s
	default:
		return ""
	}
}

func (db *DB) Count[T any](field ...any) CountBuilder[T] {
	typ, _ := getModelType[T]()
	var table *tableInfo
	if typ != nil {
		table = db.tableInfo(typ)
	}
	return CountBuilder[T]{
		db:     db,
		table:  table,
		column: extractCountColumn(field),
	}
}

func Count[T any](args ...any) CountBuilder[T] {
	var db *DB
	var field []any
	for _, arg := range args {
		if d, ok := arg.(*DB); ok {
			db = d
		} else {
			field = append(field, arg)
		}
	}
	if db != nil {
		return db.Count[T](field...)
	}
	typ, _ := getModelType[T]()
	var table *tableInfo
	if typ != nil && typ.Kind() == reflect.Struct {
		table, _ = getAdHocTableInfo(typ)
	}
	return CountBuilder[T]{
		table:  table,
		column: extractCountColumn(field),
	}
}

func (b CountBuilder[T]) Where(cond Condition) CountBuilder[T] {
	b.cond = cond
	return b
}

func (b CountBuilder[T]) Limit(amount int) CountBuilder[T] {
	if amount < 0 {
		amount = 0
	}
	b.limit = amount
	b.hasLim = true
	return b
}

func (b CountBuilder[T]) Offset(amount int) CountBuilder[T] {
	if amount < 0 {
		amount = 0
	}
	b.offset = amount
	b.hasOff = true
	return b
}

func (b CountBuilder[T]) Page(current, size int) CountBuilder[T] {
	if current < 1 {
		current = 1
	}
	if size < 0 {
		size = 0
	}
	b.limit = size
	b.offset = (current - 1) * size
	b.hasLim = true
	b.hasOff = true
	return b
}

func (b CountBuilder[T]) buildSQL(table *tableInfo, args []driver.NamedValue) (string, []driver.NamedValue) {
	if b.cond == nil && !b.hasLim && !b.hasOff {
		if b.column == "" || b.column == "*" {
			if table.defaultCountSQL != "" {
				return table.defaultCountSQL, args
			}
		} else if col, ok := table.colByName[b.column]; ok && col.countSQL != "" {
			return col.countSQL, args
		}
	}

	qb := getQueryBuffer()

	qb.WriteString(`SELECT COUNT(`)
	if b.column == "" || b.column == "*" {
		qb.WriteString(`*`)
	} else {
		qb.WriteString(`"`)
		qb.WriteString(b.column)
		qb.WriteString(`"`)
	}
	qb.WriteString(`) FROM "`)
	qb.WriteString(table.name)
	qb.WriteString(`"`)

	if b.cond != nil {
		qb.WriteString(` WHERE `)
		b.cond.writeSQL(qb)
		args = b.cond.appendArgs(args)
	}

	if b.hasLim {
		qb.WriteString(` LIMIT `)
		qb.WriteInt(b.limit)
	}
	if b.hasOff {
		qb.WriteString(` OFFSET `)
		qb.WriteInt(b.offset)
	}
	qb.WriteString(`;`)

	querySQL := table.getSelectSQL(qb.buf)
	putQueryBuffer(qb)
	return querySQL, args
}

func (b CountBuilder[T]) SQL() string {
	table := b.table
	if table == nil && b.db != nil {
		typ, _ := getModelType[T]()
		table = b.db.tableInfo(typ)
	}
	if table == nil {
		typ, _ := getModelType[T]()
		table, _ = getAdHocTableInfo(typ)
	}
	if table == nil {
		return ""
	}
	scratch := getExecScratch()
	querySQL, args := b.buildSQL(table, scratch.args)
	scratch.args = args
	putExecScratch(scratch)
	return querySQL
}

func (b CountBuilder[T]) Run(ctx context.Context, cache bool) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	table := b.table
	if table == nil {
		typ, _ := getModelType[T]()
		var err error
		table, err = b.db.getTableInfo(typ)
		if err != nil {
			return 0, err
		}
	}

	scratch := getExecScratch()
	querySQL, args := b.buildSQL(table, scratch.args)
	scratch.args = args

	conn, err := b.db.pool.Take(ctx)
	if err != nil {
		putExecScratch(scratch)
		return 0, lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "COUNT").
			Include("dema_expected", "connection from pool")
	}

	count, err := executeCountSQL(ctx, conn, table, querySQL, cache, scratch)
	putExecScratch(scratch)
	b.db.pool.Put(conn)
	return count, err
}

func (b CountBuilder[T]) executeWithConn(ctx context.Context, conn *pooledConn, table *tableInfo, cache bool) (int64, error) {
	scratch := getExecScratch()
	querySQL, args := b.buildSQL(table, scratch.args)
	scratch.args = args
	count, err := executeCountSQL(ctx, conn, table, querySQL, cache, scratch)
	putExecScratch(scratch)
	return count, err
}

func executeCountSQL(ctx context.Context, conn *pooledConn, table *tableInfo, querySQL string, cache bool, scratch *execScratch) (int64, error) {
	rows, err := conn.queryRows(ctx, querySQL, cache, scratch.args)
	if err != nil {
		return 0, lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "COUNT").
			Include("dema_sql", formatErrSQL(querySQL)).
			Include("dema_expected", "valid SQL query execution")
	}

	dest := scratch.ensureDest(1)
	var count int64
	err = rows.Next(dest)
	if err == nil {
		count = asInt64(dest[0])
	} else if err != io.EOF {
		_ = rows.Close()
		return 0, lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "COUNT").
			Include("dema_sql", formatErrSQL(querySQL)).
			Include("dema_expected", "clean row iteration")
	}

	if err := rows.Close(); err != nil {
		return 0, lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "COUNT").
			Include("dema_sql", formatErrSQL(querySQL)).
			Include("dema_expected", "clean result closing")
	}
	return count, nil
}
