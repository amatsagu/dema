package dema

import (
	"context"

	"github.com/amatsagu/lumo"
)

type DeleteBuilder[T any] struct {
	db    *DB
	table *tableInfo
	cond  Condition
}

func (db *DB) Delete[T any]() DeleteBuilder[T] {
	typ, _ := getModelType[T]()
	var table *tableInfo
	if typ != nil {
		table = db.tableInfo(typ)
	}
	return DeleteBuilder[T]{
		db:    db,
		table: table,
	}
}

func (b DeleteBuilder[T]) Where(cond Condition) DeleteBuilder[T] {
	b.cond = cond
	return b
}

func (b DeleteBuilder[T]) Returning(fields ...any) DeleteReturningBuilder[T] {
	if len(fields) == 0 {
		return DeleteReturningBuilder[T]{builder: b}
	}
	if len(fields) == 1 {
		col0 := extractReturningColName(fields[0])
		if col0 == "" || col0 == "*" {
			return DeleteReturningBuilder[T]{builder: b}
		}
		return DeleteReturningBuilder[T]{
			builder:   b,
			col0:      col0,
			numFields: 1,
		}
	}
	return DeleteReturningBuilder[T]{
		builder:   b,
		cols:      collectReturningCols(fields),
		numFields: 2,
	}
}

func (b DeleteBuilder[T]) Run(ctx context.Context, cache bool) error {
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

	if b.cond == nil {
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

	conn, err := b.db.pool.Take(ctx)
	if err != nil {
		return lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "DELETE").
			Include("dema_expected", "connection from pool")
	}

	err = b.executeWithConn(ctx, conn, table, cache)
	b.db.pool.Put(conn)
	return err
}

func (b DeleteBuilder[T]) executeWithConn(ctx context.Context, conn *pooledConn, table *tableInfo, cache bool) error {
	scratch := getExecScratch()

	if eq, ok := b.cond.(fastEqualCondition); ok {
		if col := table.findCol(eq.equalCol()); col != nil && col.deleteSQL != "" {
			scratch.args = appendNamedArg(scratch.args, eq.equalArg())
			err := conn.execSingle(ctx, col.deleteSQL, cache, scratch.args)
			putExecScratch(scratch)
			if err != nil {
				return lumo.WrapError(err).
					Include("dema_table", table.name).
					Include("dema_operation", "DELETE").
					Include("dema_sql", formatErrSQL(col.deleteSQL)).
					Include("dema_expected", "valid SQL execution")
			}
			return nil
		}
	}

	qb := getQueryBuffer()
	qb.WriteString(`DELETE FROM "`)
	qb.WriteString(table.name)
	qb.WriteString(`" WHERE `)
	b.cond.writeSQL(qb)
	scratch.args = b.cond.appendArgs(scratch.args)
	qb.WriteString(`;`)

	querySQL := table.getUpdateSQL(qb)
	putQueryBuffer(qb)

	err := conn.execSingle(ctx, querySQL, cache, scratch.args)
	putExecScratch(scratch)

	if err != nil {
		return lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "DELETE").
			Include("dema_sql", formatErrSQL(querySQL)).
			Include("dema_expected", "valid SQL execution")
	}
	return nil
}
