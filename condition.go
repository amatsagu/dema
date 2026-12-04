package dema

import (
	"database/sql/driver"
	"reflect"
	"strings"
	"time"
)

type Condition interface {
	isCondition()
	toSQL(b *strings.Builder, args *[]any)
	writeSQL(qb *queryBuffer)
	appendArgs(args []driver.NamedValue) []driver.NamedValue
}

var (
	boxedTrue   any = true
	boxedFalse  any = false
	boxedInt64s     = func() [256]any {
		var a [256]any
		for i := range a {
			a[i] = int64(i)
		}
		return a
	}()
)

func encodeValue(v any) any {
	switch v.(type) {
	case int, int64, string, uint, uint64, int32, uint32:
		return v
	default:
		return encodeOtherValue(v)
	}
}

//go:noinline
func encodeOtherValue(v any) any {
	if v == nil {
		return nil
	}
	switch val := v.(type) {
	case bool:
		if val {
			return boxedTrue
		}
		return boxedFalse
	case int16, int8, uint16, uint8, float64, float32, []byte, time.Time:
		return v
	case []rune:
		return string(val)
	case FieldEncoder:
		if encoded, err := val.EncodeDema(); err == nil {
			return encoded
		}
		return v
	case *string:
		if val == nil {
			return nil
		}
		return *val
	case *int:
		if val == nil {
			return nil
		}
		return *val
	case *int64:
		if val == nil {
			return nil
		}
		return *val
	case *int32:
		if val == nil {
			return nil
		}
		return *val
	case *int16:
		if val == nil {
			return nil
		}
		return *val
	case *int8:
		if val == nil {
			return nil
		}
		return *val
	case *uint:
		if val == nil {
			return nil
		}
		return *val
	case *uint64:
		if val == nil {
			return nil
		}
		return *val
	case *uint32:
		if val == nil {
			return nil
		}
		return *val
	case *uint16:
		if val == nil {
			return nil
		}
		return *val
	case *uint8:
		if val == nil {
			return nil
		}
		return *val
	case *bool:
		if val == nil {
			return nil
		}
		if *val {
			return boxedTrue
		}
		return boxedFalse
	case *float64:
		if val == nil {
			return nil
		}
		return *val
	case *float32:
		if val == nil {
			return nil
		}
		return *val
	case *[]rune:
		if val == nil {
			return nil
		}
		return string(*val)
	case *[]byte:
		if val == nil {
			return nil
		}
		return *val
	case *time.Time:
		if val == nil {
			return nil
		}
		return *val
	default:
		if scalar, ok := unwrapScalarWrapper(v); ok {
			return encodeValue(scalar)
		}
		rv := reflect.ValueOf(v)
		if rv.Kind() == reflect.Pointer {
			if rv.IsNil() {
				return nil
			}
			return encodeValue(rv.Elem().Interface())
		}
		return v
	}
}

// boxSmallInt64 avoids heap allocation for small non-negative integers via a static table.
func boxSmallInt64(v int64) any {
	if uint64(v) < 256 {
		return boxedInt64s[v]
	}
	return v
}

// normalizeDriverArg keeps already-valid driver.Value and small-int arguments zero-alloc on hot paths,
// falling back to full normalization for uncommon scalar, pointer, and FieldEncoder types.
func normalizeDriverArg(v any) any {
	switch val := v.(type) {
	case string, int64, float64, bool, []byte, time.Time, nil:
		return v
	case int:
		return boxSmallInt64(int64(val))
	}
	return encodeDriverValue(v)
}

func encodeDriverValue(v any) any {
	switch val := v.(type) {
	case nil:
		return nil
	case int64, float64, string, []byte, time.Time:
		return v
	case bool:
		if val {
			return boxedTrue
		}
		return boxedFalse
	case int:
		if uint(val) < 256 {
			return boxedInt64s[val]
		}
		return int64(val)
	case uint32:
		if val < 256 {
			return boxedInt64s[val]
		}
		return int64(val)
	case int32:
		if uint32(val) < 256 {
			return boxedInt64s[val]
		}
		return int64(val)
	case uint:
		if val < 256 {
			return boxedInt64s[val]
		}
		return int64(val)
	case uint64:
		if val < 256 {
			return boxedInt64s[val]
		}
		return int64(val)
	default:
		return encodeOtherDriverValue(v)
	}
}

//go:noinline
func encodeOtherDriverValue(v any) any {
	if v == nil {
		return nil
	}
	switch val := v.(type) {
	case int16:
		if uint16(val) < 256 {
			return boxedInt64s[val]
		}
		return int64(val)
	case int8:
		if val >= 0 {
			return boxedInt64s[val]
		}
		return int64(val)
	case uint16:
		if val < 256 {
			return boxedInt64s[val]
		}
		return int64(val)
	case uint8:
		return boxedInt64s[val]
	case float32:
		return float64(val)
	case []rune:
		return string(val)
	case FieldEncoder:
		if encoded, err := val.EncodeDema(); err == nil {
			return encodeDriverValue(encoded)
		}
		return v
	case *string:
		if val == nil {
			return nil
		}
		return *val
	case *int:
		if val == nil {
			return nil
		}
		if uint(*val) < 256 {
			return boxedInt64s[*val]
		}
		return int64(*val)
	case *int64:
		if val == nil {
			return nil
		}
		if uint64(*val) < 256 {
			return boxedInt64s[*val]
		}
		return *val
	case *int32:
		if val == nil {
			return nil
		}
		if uint32(*val) < 256 {
			return boxedInt64s[*val]
		}
		return int64(*val)
	case *int16:
		if val == nil {
			return nil
		}
		if uint16(*val) < 256 {
			return boxedInt64s[*val]
		}
		return int64(*val)
	case *int8:
		if val == nil {
			return nil
		}
		if *val >= 0 {
			return boxedInt64s[*val]
		}
		return int64(*val)
	case *uint:
		if val == nil {
			return nil
		}
		if *val < 256 {
			return boxedInt64s[*val]
		}
		return int64(*val)
	case *uint64:
		if val == nil {
			return nil
		}
		if *val < 256 {
			return boxedInt64s[*val]
		}
		return int64(*val)
	case *uint32:
		if val == nil {
			return nil
		}
		if *val < 256 {
			return boxedInt64s[*val]
		}
		return int64(*val)
	case *uint16:
		if val == nil {
			return nil
		}
		if *val < 256 {
			return boxedInt64s[*val]
		}
		return int64(*val)
	case *uint8:
		if val == nil {
			return nil
		}
		return boxedInt64s[*val]
	case *bool:
		if val == nil {
			return nil
		}
		if *val {
			return boxedTrue
		}
		return boxedFalse
	case *float64:
		if val == nil {
			return nil
		}
		return *val
	case *float32:
		if val == nil {
			return nil
		}
		return float64(*val)
	case *[]rune:
		if val == nil {
			return nil
		}
		return string(*val)
	case *[]byte:
		if val == nil {
			return nil
		}
		return *val
	case *time.Time:
		if val == nil {
			return nil
		}
		return *val
	default:
		if scalar, ok := unwrapScalarWrapper(v); ok {
			return encodeDriverValue(scalar)
		}
		rv := reflect.ValueOf(v)
		switch rv.Kind() {
		case reflect.Pointer:
			if rv.IsNil() {
				return nil
			}
			return encodeDriverValue(rv.Elem().Interface())
		case reflect.Int, reflect.Int64, reflect.Int32, reflect.Int16, reflect.Int8:
			iv := rv.Int()
			if uint64(iv) < 256 {
				return boxedInt64s[iv]
			}
			return iv
		case reflect.Uint, reflect.Uint64, reflect.Uint32, reflect.Uint16, reflect.Uint8, reflect.Uintptr:
			uv := rv.Uint()
			if uv < 256 {
				return boxedInt64s[uv]
			}
			return int64(uv)
		case reflect.Float64, reflect.Float32:
			return rv.Float()
		case reflect.String:
			return rv.String()
		case reflect.Bool:
			if rv.Bool() {
				return boxedTrue
			}
			return boxedFalse
		case reflect.Slice:
			elemKind := rv.Type().Elem().Kind()
			if elemKind == reflect.Uint8 {
				return rv.Bytes()
			}
			if elemKind == reflect.Int32 {
				if runes, ok := rv.Interface().([]rune); ok {
					return string(runes)
				}
			}
		}
		return v
	}
}

type fastEqualCondition interface {
	Condition
	equalCol() string
	equalArg() any
}

type equalCond[V any] struct {
	val V
	col string
}

func (c equalCond[V]) isCondition()     { _ = c.col }
func (c equalCond[V]) equalCol() string { return c.col }
func (c equalCond[V]) equalArg() any {
	switch val := any(c.val).(type) {
	case int:
		return boxSmallInt64(int64(val))
	case uint32:
		return boxSmallInt64(int64(val))
	case int64:
		return boxSmallInt64(val)
	case string:
		return val
	}
	return normalizeDriverArg(c.val)
}
func (c equalCond[V]) toSQL(b *strings.Builder, args *[]any) {
	qb := getQueryBuffer()
	c.writeSQL(qb)
	b.Write(qb.Bytes())
	putQueryBuffer(qb)
	*args = append(*args, encodeValue(c.val))
}
func (c equalCond[V]) writeSQL(qb *queryBuffer) {
	qb.WriteString(c.col)
	qb.WriteString(" = ?")
}
func (c equalCond[V]) appendArgs(args []driver.NamedValue) []driver.NamedValue {
	return appendNamedArg(args, c.equalArg())
}

func Equal[T any, V any](field Field[T, V], val V) Condition {
	return equalCond[V]{col: field.Name, val: val}
}

type greaterCond[V any] struct {
	val V
	col string
}

func (c greaterCond[V]) isCondition() { _ = c.col }
func (c greaterCond[V]) toSQL(b *strings.Builder, args *[]any) {
	qb := getQueryBuffer()
	c.writeSQL(qb)
	b.Write(qb.Bytes())
	putQueryBuffer(qb)
	*args = append(*args, encodeValue(c.val))
}
func (c greaterCond[V]) writeSQL(qb *queryBuffer) {
	qb.WriteString(c.col)
	qb.WriteString(" > ?")
}
func (c greaterCond[V]) appendArgs(args []driver.NamedValue) []driver.NamedValue {
	return appendNamedArg(args, encodeDriverValue(c.val))
}

func Greater[T any, V any](field Field[T, V], val V) Condition {
	return greaterCond[V]{col: field.Name, val: val}
}

type lesserCond[V any] struct {
	val V
	col string
}

func (c lesserCond[V]) isCondition() { _ = c.col }
func (c lesserCond[V]) toSQL(b *strings.Builder, args *[]any) {
	qb := getQueryBuffer()
	c.writeSQL(qb)
	b.Write(qb.Bytes())
	putQueryBuffer(qb)
	*args = append(*args, encodeValue(c.val))
}
func (c lesserCond[V]) writeSQL(qb *queryBuffer) {
	qb.WriteString(c.col)
	qb.WriteString(" < ?")
}
func (c lesserCond[V]) appendArgs(args []driver.NamedValue) []driver.NamedValue {
	return appendNamedArg(args, encodeDriverValue(c.val))
}

func Lesser[T any, V any](field Field[T, V], val V) Condition {
	return lesserCond[V]{col: field.Name, val: val}
}

type withinCond[V any] struct {
	col  string
	vals []V
}

func (c withinCond[V]) isCondition() { _ = c.col }
func (c withinCond[V]) toSQL(b *strings.Builder, args *[]any) {
	qb := getQueryBuffer()
	c.writeSQL(qb)
	b.Write(qb.Bytes())
	putQueryBuffer(qb)
	for _, v := range c.vals {
		*args = append(*args, encodeValue(v))
	}
}
func (c withinCond[V]) writeSQL(qb *queryBuffer) {
	if len(c.vals) == 0 {
		qb.WriteString("0 = 1")
		return
	}
	qb.WriteString(c.col)
	qb.WriteString(" IN (")
	for i := range c.vals {
		if i > 0 {
			qb.WriteString(", ")
		}
		qb.WriteString("?")
	}
	qb.WriteString(")")
}
func (c withinCond[V]) appendArgs(args []driver.NamedValue) []driver.NamedValue {
	for _, v := range c.vals {
		args = appendNamedArg(args, encodeDriverValue(v))
	}
	return args
}

func Within[T any, V any](field Field[T, V], values ...V) Condition {
	if len(values) == 0 {
		return withinCond[V]{col: field.Name}
	}
	vals := make([]V, len(values))
	copy(vals, values)
	return withinCond[V]{col: field.Name, vals: vals}
}

type notWithinCond[V any] struct {
	col  string
	vals []V
}

func (c notWithinCond[V]) isCondition() { _ = c.col }
func (c notWithinCond[V]) toSQL(b *strings.Builder, args *[]any) {
	qb := getQueryBuffer()
	c.writeSQL(qb)
	b.Write(qb.Bytes())
	putQueryBuffer(qb)
	for _, v := range c.vals {
		*args = append(*args, encodeValue(v))
	}
}
func (c notWithinCond[V]) writeSQL(qb *queryBuffer) {
	if len(c.vals) == 0 {
		qb.WriteString("1 = 1")
		return
	}
	qb.WriteString(c.col)
	qb.WriteString(" NOT IN (")
	for i := range c.vals {
		if i > 0 {
			qb.WriteString(", ")
		}
		qb.WriteString("?")
	}
	qb.WriteString(")")
}
func (c notWithinCond[V]) appendArgs(args []driver.NamedValue) []driver.NamedValue {
	for _, v := range c.vals {
		args = appendNamedArg(args, encodeDriverValue(v))
	}
	return args
}

func NotWithin[T any, V any](field Field[T, V], values ...V) Condition {
	if len(values) == 0 {
		return notWithinCond[V]{col: field.Name}
	}
	vals := make([]V, len(values))
	copy(vals, values)
	return notWithinCond[V]{col: field.Name, vals: vals}
}

type rangeCond[V any] struct {
	min V
	max V
	col string
}

func (c rangeCond[V]) isCondition() { _ = c.col }
func (c rangeCond[V]) toSQL(b *strings.Builder, args *[]any) {
	qb := getQueryBuffer()
	c.writeSQL(qb)
	b.Write(qb.Bytes())
	putQueryBuffer(qb)
	*args = append(*args, encodeValue(c.min), encodeValue(c.max))
}
func (c rangeCond[V]) writeSQL(qb *queryBuffer) {
	qb.WriteString(c.col)
	qb.WriteString(" BETWEEN ? AND ?")
}
func (c rangeCond[V]) appendArgs(args []driver.NamedValue) []driver.NamedValue {
	args = appendNamedArg(args, encodeDriverValue(c.min))
	return appendNamedArg(args, encodeDriverValue(c.max))
}

func Range[T any, V any](field Field[T, V], min, max V) Condition {
	return rangeCond[V]{col: field.Name, min: min, max: max}
}

type outsideRangeCond[V any] struct {
	min V
	max V
	col string
}

func (c outsideRangeCond[V]) isCondition() { _ = c.col }
func (c outsideRangeCond[V]) toSQL(b *strings.Builder, args *[]any) {
	qb := getQueryBuffer()
	c.writeSQL(qb)
	b.Write(qb.Bytes())
	putQueryBuffer(qb)
	*args = append(*args, encodeValue(c.min), encodeValue(c.max))
}
func (c outsideRangeCond[V]) writeSQL(qb *queryBuffer) {
	qb.WriteString(c.col)
	qb.WriteString(" NOT BETWEEN ? AND ?")
}
func (c outsideRangeCond[V]) appendArgs(args []driver.NamedValue) []driver.NamedValue {
	args = appendNamedArg(args, encodeDriverValue(c.min))
	return appendNamedArg(args, encodeDriverValue(c.max))
}

func OutsideRange[T any, V any](field Field[T, V], min, max V) Condition {
	return outsideRangeCond[V]{col: field.Name, min: min, max: max}
}

type binaryCond struct {
	a  Condition
	b  Condition
	op string
}

func (c binaryCond) isCondition() { _ = c.op }
func (c binaryCond) toSQL(b *strings.Builder, args *[]any) {
	if c.a == nil && c.b == nil {
		return
	}
	if c.a == nil {
		c.b.toSQL(b, args)
		return
	}
	if c.b == nil {
		c.a.toSQL(b, args)
		return
	}
	b.WriteByte('(')
	c.a.toSQL(b, args)
	b.WriteString(") ")
	b.WriteString(c.op)
	b.WriteString(" (")
	c.b.toSQL(b, args)
	b.WriteByte(')')
}
func (c binaryCond) writeSQL(qb *queryBuffer) {
	if c.a == nil && c.b == nil {
		return
	}
	if c.a == nil {
		c.b.writeSQL(qb)
		return
	}
	if c.b == nil {
		c.a.writeSQL(qb)
		return
	}
	qb.WriteString("(")
	c.a.writeSQL(qb)
	qb.WriteString(") ")
	qb.WriteString(c.op)
	qb.WriteString(" (")
	c.b.writeSQL(qb)
	qb.WriteString(")")
}
func (c binaryCond) appendArgs(args []driver.NamedValue) []driver.NamedValue {
	if c.a != nil {
		args = c.a.appendArgs(args)
	}
	if c.b != nil {
		args = c.b.appendArgs(args)
	}
	return args
}

func Or(a, b Condition) Condition {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return binaryCond{op: "OR", a: a, b: b}
}

func And(a, b Condition) Condition {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return binaryCond{op: "AND", a: a, b: b}
}

func ConditionSQL(c Condition) (string, []any) {
	if c == nil {
		return "", nil
	}
	var b strings.Builder
	var args []any
	c.toSQL(&b, &args)
	return b.String(), args
}
