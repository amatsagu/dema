package dema

import (
	"context"
	"database/sql/driver"
	"io"
	"reflect"
	"unsafe"

	"github.com/amatsagu/lumo"
)

type orderClause struct {
	col string
	dir OrderDirection
}

type SelectBuilder[T any] struct {
	cond        Condition
	table       *tableInfo
	db          *DB
	order0      orderClause
	order1      orderClause
	extraOrders []orderClause
	limit       int
	offset      int
	numOrders   uint8
	hasLim      bool
	hasOff      bool
	isPtrModel  bool
}

func (db *DB) Select[T any]() SelectBuilder[T] {
	typ, isPtr := getModelType[T]()
	var table *tableInfo
	if typ != nil {
		table = db.tableInfo(typ)
	}
	return SelectBuilder[T]{
		db:         db,
		table:      table,
		isPtrModel: isPtr,
	}
}

func (b SelectBuilder[T]) Where(cond Condition) SelectBuilder[T] {
	b.cond = cond
	return b
}

func (b SelectBuilder[T]) OrderBy[V any](field Field[T, V], dir OrderDirection) SelectBuilder[T] {
	o := orderClause{col: field.Name, dir: dir}
	switch b.numOrders {
	case 0:
		b.order0 = o
	case 1:
		b.order1 = o
	default:
		b.extraOrders = append(b.extraOrders, o)
	}
	b.numOrders++
	return b
}

func (b SelectBuilder[T]) Limit(amount int) SelectBuilder[T] {
	if amount < 0 {
		amount = 0
	}
	b.limit = amount
	b.hasLim = true
	return b
}

// Applies 1-indexed pagination (current page, page size).
func (b SelectBuilder[T]) Page(current, size int) SelectBuilder[T] {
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

func (b SelectBuilder[T]) buildSQL(table *tableInfo, args []driver.NamedValue) (string, []driver.NamedValue) {
	if b.cond == nil && b.numOrders == 0 && !b.hasLim && !b.hasOff {
		return table.defaultSelectSQL, args
	}

	if b.cond != nil && b.numOrders == 0 && !b.hasOff {
		if eq, ok := b.cond.(fastEqualCondition); ok {
			if col := table.findCol(eq.equalCol()); col != nil {
				if b.hasLim && b.limit == 1 {
					return col.equalLimit1SQL, appendNamedArg(args, eq.equalArg())
				}
				if !b.hasLim {
					return col.equalSQL, appendNamedArg(args, eq.equalArg())
				}
			}
		}
	}

	qb := getQueryBuffer()
	qb.WriteString(table.defaultSelectSQL)

	if b.cond != nil {
		qb.WriteString(" WHERE ")
		b.cond.writeSQL(qb)
		args = b.cond.appendArgs(args)
	}

	if b.numOrders > 0 {
		qb.WriteString(" ORDER BY ")
		for i := uint8(0); i < b.numOrders; i++ {
			if i > 0 {
				qb.WriteString(", ")
			}
			var ord orderClause
			switch i {
			case 0:
				ord = b.order0
			case 1:
				ord = b.order1
			default:
				ord = b.extraOrders[i-2]
			}
			qb.WriteString(`"`)
			qb.WriteString(ord.col)
			qb.WriteString(`" `)
			qb.WriteString(string(ord.dir))
		}
	}

	if b.hasLim {
		qb.WriteString(" LIMIT ")
		qb.WriteInt(b.limit)
	}
	if b.hasOff {
		qb.WriteString(" OFFSET ")
		qb.WriteInt(b.offset)
	}

	querySQL := table.getSelectSQL(qb.buf)
	putQueryBuffer(qb)
	return querySQL, args
}

func (b SelectBuilder[T]) Run(ctx context.Context, cache bool) ([]T, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	table := b.table
	isPtrModel := b.isPtrModel
	if table == nil {
		var err error
		var typ reflect.Type
		typ, isPtrModel = getModelType[T]()
		table, err = b.db.getTableInfo(typ)
		if err != nil {
			return nil, err
		}
	}

	scratch := getExecScratch()
	querySQL, args := b.buildSQL(table, scratch.args)
	scratch.args = args

	conn, err := b.db.pool.Take(ctx)
	if err != nil {
		putExecScratch(scratch)
		return nil, lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "SELECT").
			Include("dema_expected", "connection from pool")
	}

	results, err := executeSelectSQL[T](ctx, conn, table, isPtrModel, cache, b.hasLim, b.limit, querySQL, scratch)
	putExecScratch(scratch)
	b.db.pool.Put(conn)
	return results, err
}

func executeSelectSQL[T any](ctx context.Context, conn *pooledConn, table *tableInfo, isPtrModel bool, cache bool, hasLim bool, limit int, querySQL string, scratch *execScratch) ([]T, error) {
	rows, err := conn.queryRows(ctx, querySQL, cache, scratch.args)
	if err != nil {
		return nil, lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "SELECT").
			Include("dema_sql", formatErrSQL(querySQL)).
			Include("dema_expected", "valid SQL query execution")
	}

	dest := scratch.ensureDest(len(table.allCols))

	if hasLim && limit == 1 && !isPtrModel {
		err = rows.Next(dest)
		if err == io.EOF {
			if closeErr := rows.Close(); closeErr != nil {
				return nil, lumo.WrapError(closeErr).
					Include("dema_table", table.name).
					Include("dema_operation", "SELECT").
					Include("dema_sql", formatErrSQL(querySQL)).
					Include("dema_expected", "clean result closing")
			}
			return nil, nil
		}
		if err != nil {
			_ = rows.Close()
			return nil, lumo.WrapError(err).
				Include("dema_table", table.name).
				Include("dema_operation", "SELECT").
				Include("dema_sql", formatErrSQL(querySQL)).
				Include("dema_expected", "clean row iteration")
		}

		results := make([]T, 1)
		scanErr := table.scanRowDirectVals(dest, unsafe.Pointer(&results[0]))
		closeErr := rows.Close()
		if scanErr != nil {
			return nil, lumo.WrapError(scanErr).
				Include("dema_table", table.name).
				Include("dema_operation", "SELECT").
				Include("dema_sql", formatErrSQL(querySQL)).
				Include("dema_expected", "row scan into struct fields")
		}
		if closeErr != nil {
			return nil, lumo.WrapError(closeErr).
				Include("dema_table", table.name).
				Include("dema_operation", "SELECT").
				Include("dema_sql", formatErrSQL(querySQL)).
				Include("dema_expected", "clean result closing")
		}
		return results, nil
	}

	err = rows.Next(dest)
	if err == io.EOF {
		if closeErr := rows.Close(); closeErr != nil {
			return nil, lumo.WrapError(closeErr).
				Include("dema_table", table.name).
				Include("dema_operation", "SELECT").
				Include("dema_sql", formatErrSQL(querySQL)).
				Include("dema_expected", "clean result closing")
		}
		return nil, nil
	}
	if err != nil {
		_ = rows.Close()
		return nil, lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "SELECT").
			Include("dema_sql", formatErrSQL(querySQL)).
			Include("dema_expected", "clean row iteration")
	}

	capHint := 16
	if hasLim && limit > 0 {
		if limit < 256 {
			capHint = limit
		} else {
			capHint = 256
		}
	}
	results := make([]T, 0, capHint)

	for {
		if isPtrModel {
			elem := reflect.New(table.typ)
			if err := table.scanRowDirectVals(dest, elem.UnsafePointer()); err != nil {
				_ = rows.Close()
				return nil, lumo.WrapError(err).
					Include("dema_table", table.name).
					Include("dema_operation", "SELECT").
					Include("dema_sql", formatErrSQL(querySQL)).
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
			if err := table.scanRowDirectVals(dest, unsafe.Pointer(&results[idx])); err != nil {
				_ = rows.Close()
				return nil, lumo.WrapError(err).
					Include("dema_table", table.name).
					Include("dema_operation", "SELECT").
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
				Include("dema_operation", "SELECT").
				Include("dema_sql", formatErrSQL(querySQL)).
				Include("dema_expected", "clean row iteration")
		}
	}

	if err := rows.Close(); err != nil {
		return nil, lumo.WrapError(err).
			Include("dema_table", table.name).
			Include("dema_operation", "SELECT").
			Include("dema_sql", formatErrSQL(querySQL)).
			Include("dema_expected", "clean result closing")
	}
	return results, nil
}
