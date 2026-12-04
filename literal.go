package dema

import (
	"database/sql/driver"
	"encoding/hex"
	"math"
	"strconv"
	"strings"
)

type literalCond struct {
	col     string
	op      string
	literal string
	arg     any
	useArg  bool
}

func (c literalCond) isCondition() { _ = c.col }
func (c literalCond) toSQL(b *strings.Builder, args *[]any) {
	qb := getQueryBuffer()
	c.writeSQL(qb)
	b.Write(qb.Bytes())
	putQueryBuffer(qb)
	if c.useArg {
		*args = append(*args, c.arg)
	}
}
func (c literalCond) writeSQL(qb *queryBuffer) {
	qb.WriteString(c.col)
	qb.WriteString(c.op)
	if c.useArg {
		qb.WriteString("?")
		return
	}
	qb.WriteString(c.literal)
}
func (c literalCond) appendArgs(args []driver.NamedValue) []driver.NamedValue {
	if c.useArg {
		return appendNamedArg(args, c.arg)
	}
	return args
}

// Value compares field to a literal SQL value. Scalar values are inlined so
// SQLite can use partial indexes whose predicate contains a literal constant.
// Unsupported values fall back to a bound parameter.
func Value[T any, V any](field Field[T, V], val V) Condition {
	return newLiteralCond(field.Name, true, val)
}

// NotValue is the literal-value counterpart of Value and emits `field != value`
// (or `field IS NOT NULL` for a nil value).
func NotValue[T any, V any](field Field[T, V], val V) Condition {
	return newLiteralCond(field.Name, false, val)
}

func newLiteralCond(col string, equal bool, val any) Condition {
	encoded := encodeDriverValue(val)
	if encoded == nil {
		if equal {
			return literalCond{col: col, op: " IS NULL"}
		}
		return literalCond{col: col, op: " IS NOT NULL"}
	}

	literal, ok := sqlLiteral(encoded)
	if !ok {
		return literalCond{col: col, op: ternary(equal, " = ", " != "), arg: encoded, useArg: true}
	}
	return literalCond{col: col, op: ternary(equal, " = ", " != "), literal: literal}
}

func ternary[T any](condition bool, a, b T) T {
	if condition {
		return a
	}
	return b
}

func sqlLiteral(v any) (string, bool) {
	switch val := v.(type) {
	case bool:
		if val {
			return "1", true
		}
		return "0", true
	case int64:
		return strconv.FormatInt(val, 10), true
	case float64:
		if math.IsNaN(val) || math.IsInf(val, 0) {
			return "", false
		}
		return strconv.FormatFloat(val, 'g', -1, 64), true
	case string:
		if strings.IndexByte(val, 0) >= 0 {
			return "", false
		}
		return "'" + strings.ReplaceAll(val, "'", "''") + "'", true
	case []byte:
		return "X'" + hex.EncodeToString(val) + "'", true
	default:
		return "", false
	}
}
