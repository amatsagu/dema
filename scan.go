package dema

import (
	"database/sql/driver"
	"fmt"
	"reflect"
	"strconv"
	"time"
	"unsafe"
)

func asInt64(v driver.Value) int64 {
	if x, ok := v.(int64); ok {
		return x
	}
	return asInt64Slow(v)
}

//go:noinline
func asInt64Slow(v driver.Value) int64 {
	switch x := v.(type) {
	case bool:
		if x {
			return 1
		}
		return 0
	case float64:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	case []byte:
		n, _ := strconv.ParseInt(string(x), 10, 64)
		return n
	case time.Time:
		return x.Unix()
	default:
		return 0
	}
}

func asFloat64(v driver.Value) float64 {
	if x, ok := v.(float64); ok {
		return x
	}
	return asFloat64Slow(v)
}

//go:noinline
func asFloat64Slow(v driver.Value) float64 {
	switch x := v.(type) {
	case int64:
		return float64(x)
	case bool:
		if x {
			return 1
		}
		return 0
	case string:
		f, _ := strconv.ParseFloat(x, 64)
		return f
	case []byte:
		f, _ := strconv.ParseFloat(string(x), 64)
		return f
	default:
		return 0
	}
}

func asBool(v driver.Value) bool {
	switch x := v.(type) {
	case int64:
		return x != 0
	case bool:
		return x
	default:
		return asBoolSlow(v)
	}
}

//go:noinline
func asBoolSlow(v driver.Value) bool {
	switch x := v.(type) {
	case float64:
		return x != 0
	case string:
		b, _ := strconv.ParseBool(x)
		return b
	case []byte:
		b, _ := strconv.ParseBool(string(x))
		return b
	default:
		return false
	}
}

func asString(v driver.Value) string {
	if s, ok := v.(string); ok {
		return s
	}
	return asStringSlow(v)
}

//go:noinline
func asStringSlow(v driver.Value) string {
	switch x := v.(type) {
	case []byte:
		return string(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case time.Time:
		return x.Format(time.RFC3339Nano)
	default:
		return ""
	}
}

func asBytes(v driver.Value) []byte {
	if b, ok := v.([]byte); ok {
		return b
	}
	return asBytesSlow(v)
}

//go:noinline
func asBytesSlow(v driver.Value) []byte {
	switch x := v.(type) {
	case string:
		return []byte(x)
	default:
		return nil
	}
}

func scanColVal(v driver.Value, col *colInfo, base unsafe.Pointer) error {
	fieldPtr := unsafe.Add(base, col.offset)

	if v == nil {
		if col.isPtr {
			*(*uintptr)(fieldPtr) = 0
		}
		return nil
	}

	if col.isDecoder {
		if col.isPtr {
			elem := reflect.New(col.typ.Elem())
			dec := elem.Interface().(FieldDecoder)
			if err := dec.DecodeDema(v); err != nil {
				return fmt.Errorf("column %q: %w", col.name, err)
			}
			*(*unsafe.Pointer)(fieldPtr) = elem.UnsafePointer()
			return nil
		}
		dec := reflect.NewAt(col.typ, fieldPtr).Interface().(FieldDecoder)
		if err := dec.DecodeDema(v); err != nil {
			return fmt.Errorf("column %q: %w", col.name, err)
		}
		return nil
	}

	if col.isScalarWrapper {
		if col.isPtr {
			elem := reflect.New(col.typ.Elem())
			writeScalarValue(unsafe.Add(elem.UnsafePointer(), col.scalarOffset), col.scalarKind, v)
			*(*unsafe.Pointer)(fieldPtr) = elem.UnsafePointer()
			return nil
		}
		writeScalarValue(unsafe.Add(fieldPtr, col.scalarOffset), col.scalarKind, v)
		return nil
	}

	if col.isPtr {
		switch col.elemKind {
		case reflect.String:
			s := asString(v)
			*(**string)(fieldPtr) = &s
		case reflect.Int:
			val := int(asInt64(v))
			*(**int)(fieldPtr) = &val
		case reflect.Int64:
			val := asInt64(v)
			*(**int64)(fieldPtr) = &val
		case reflect.Int32:
			val := int32(asInt64(v))
			*(**int32)(fieldPtr) = &val
		case reflect.Int16:
			val := int16(asInt64(v))
			*(**int16)(fieldPtr) = &val
		case reflect.Int8:
			val := int8(asInt64(v))
			*(**int8)(fieldPtr) = &val
		case reflect.Uint:
			val := uint(asInt64(v))
			*(**uint)(fieldPtr) = &val
		case reflect.Uint64:
			val := uint64(asInt64(v))
			*(**uint64)(fieldPtr) = &val
		case reflect.Uint32:
			val := uint32(asInt64(v))
			*(**uint32)(fieldPtr) = &val
		case reflect.Uint16:
			val := uint16(asInt64(v))
			*(**uint16)(fieldPtr) = &val
		case reflect.Uint8:
			val := uint8(asInt64(v))
			*(**uint8)(fieldPtr) = &val
		case reflect.Bool:
			val := asBool(v)
			*(**bool)(fieldPtr) = &val
		case reflect.Float64:
			val := asFloat64(v)
			*(**float64)(fieldPtr) = &val
		case reflect.Float32:
			val := float32(asFloat64(v))
			*(**float32)(fieldPtr) = &val
		default:
			if col.isRuneSlice {
				val := []rune(asString(v))
				*(**[]rune)(fieldPtr) = &val
			} else if col.elemKind == reflect.Slice && col.typ.Elem().Elem().Kind() == reflect.Uint8 {
				buf := asBytes(v)
				*(**[]byte)(fieldPtr) = &buf
			}
		}
		return nil
	}

	if col.isRuneSlice {
		*(*[]rune)(fieldPtr) = []rune(asString(v))
		return nil
	}
	if col.kind == reflect.Slice && col.typ.Elem().Kind() == reflect.Uint8 {
		*(*[]byte)(fieldPtr) = asBytes(v)
		return nil
	}

	switch col.kind {
	case reflect.Int:
		*(*int)(fieldPtr) = int(asInt64(v))
	case reflect.Int64:
		*(*int64)(fieldPtr) = asInt64(v)
	case reflect.Int32:
		*(*int32)(fieldPtr) = int32(asInt64(v))
	case reflect.Int16:
		*(*int16)(fieldPtr) = int16(asInt64(v))
	case reflect.Int8:
		*(*int8)(fieldPtr) = int8(asInt64(v))
	case reflect.Uint:
		*(*uint)(fieldPtr) = uint(asInt64(v))
	case reflect.Uint64:
		*(*uint64)(fieldPtr) = uint64(asInt64(v))
	case reflect.Uint32:
		*(*uint32)(fieldPtr) = uint32(asInt64(v))
	case reflect.Uint16:
		*(*uint16)(fieldPtr) = uint16(asInt64(v))
	case reflect.Uint8:
		*(*uint8)(fieldPtr) = uint8(asInt64(v))
	case reflect.Bool:
		*(*bool)(fieldPtr) = asBool(v)
	case reflect.Float64:
		*(*float64)(fieldPtr) = asFloat64(v)
	case reflect.Float32:
		*(*float32)(fieldPtr) = float32(asFloat64(v))
	case reflect.String:
		*(*string)(fieldPtr) = asString(v)
	}
	return nil
}

func (t *tableInfo) scanRowDirectVals(dest []driver.Value, base unsafe.Pointer) error {
	if len(t.allCols) == 0 {
		return nil
	}
	_ = dest[len(t.allCols)-1]
	for i, col := range t.allCols {
		v := dest[i]
		fieldPtr := unsafe.Add(base, col.offset)

		if v == nil {
			if col.isPtr {
				*(*uintptr)(fieldPtr) = 0
			}
			continue
		}

		if col.isPtr {
			switch col.scanKind {
			case reflect.String:
				s := asString(v)
				*(**string)(fieldPtr) = &s
			case reflect.Int:
				val := int(asInt64(v))
				*(**int)(fieldPtr) = &val
			case reflect.Int64:
				val := asInt64(v)
				*(**int64)(fieldPtr) = &val
			case reflect.Uint32:
				val := uint32(asInt64(v))
				*(**uint32)(fieldPtr) = &val
			case reflect.Bool:
				val := asBool(v)
				*(**bool)(fieldPtr) = &val
			case reflect.Float64:
				val := asFloat64(v)
				*(**float64)(fieldPtr) = &val
			default:
				if err := scanColVal(v, col, base); err != nil {
					return err
				}
			}
			continue
		}

		switch col.scanKind {
		case reflect.Int:
			*(*int)(fieldPtr) = int(asInt64(v))
		case reflect.Int64:
			*(*int64)(fieldPtr) = asInt64(v)
		case reflect.Uint32:
			*(*uint32)(fieldPtr) = uint32(asInt64(v))
		case reflect.String:
			*(*string)(fieldPtr) = asString(v)
		case reflect.Bool:
			*(*bool)(fieldPtr) = asBool(v)
		case reflect.Float64:
			*(*float64)(fieldPtr) = asFloat64(v)
		case reflect.Int32:
			*(*int32)(fieldPtr) = int32(asInt64(v))
		case reflect.Uint64:
			*(*uint64)(fieldPtr) = uint64(asInt64(v))
		case reflect.Uint:
			*(*uint)(fieldPtr) = uint(asInt64(v))
		default:
			if err := scanColVal(v, col, base); err != nil {
				return err
			}
		}
	}
	return nil
}

func (t *tableInfo) scanRowMappedVals(dest []driver.Value, colMap []*colInfo, base unsafe.Pointer) error {
	if len(colMap) == 0 {
		return nil
	}
	_ = dest[len(colMap)-1]
	for i, col := range colMap {
		if col == nil {
			continue
		}
		v := dest[i]
		fieldPtr := unsafe.Add(base, col.offset)

		if v == nil {
			if col.isPtr {
				*(*uintptr)(fieldPtr) = 0
			}
			continue
		}

		if col.isPtr {
			switch col.scanKind {
			case reflect.String:
				s := asString(v)
				*(**string)(fieldPtr) = &s
			case reflect.Int:
				val := int(asInt64(v))
				*(**int)(fieldPtr) = &val
			case reflect.Int64:
				val := asInt64(v)
				*(**int64)(fieldPtr) = &val
			case reflect.Uint32:
				val := uint32(asInt64(v))
				*(**uint32)(fieldPtr) = &val
			case reflect.Bool:
				val := asBool(v)
				*(**bool)(fieldPtr) = &val
			case reflect.Float64:
				val := asFloat64(v)
				*(**float64)(fieldPtr) = &val
			default:
				if err := scanColVal(v, col, base); err != nil {
					return err
				}
			}
			continue
		}

		switch col.scanKind {
		case reflect.Int:
			*(*int)(fieldPtr) = int(asInt64(v))
		case reflect.Int64:
			*(*int64)(fieldPtr) = asInt64(v)
		case reflect.Uint32:
			*(*uint32)(fieldPtr) = uint32(asInt64(v))
		case reflect.String:
			*(*string)(fieldPtr) = asString(v)
		case reflect.Bool:
			*(*bool)(fieldPtr) = asBool(v)
		case reflect.Float64:
			*(*float64)(fieldPtr) = asFloat64(v)
		case reflect.Int32:
			*(*int32)(fieldPtr) = int32(asInt64(v))
		case reflect.Uint64:
			*(*uint64)(fieldPtr) = uint64(asInt64(v))
		case reflect.Uint:
			*(*uint)(fieldPtr) = uint(asInt64(v))
		default:
			if err := scanColVal(v, col, base); err != nil {
				return err
			}
		}
	}
	return nil
}

func isScalarType(typ reflect.Type) bool {
	if typ == nil || typ.Kind() != reflect.Struct {
		return true
	}
	if typ.Implements(decoderType) || reflect.PointerTo(typ).Implements(decoderType) {
		return true
	}
	_, ok := inspectScalarWrapper(typ)
	return ok
}

func scanScalar[T any](v driver.Value) (T, error) {
	var res T
	if v == nil {
		return res, nil
	}

	switch p := any(&res).(type) {
	case *int:
		*p = int(asInt64(v))
	case *int64:
		*p = asInt64(v)
	case *int32:
		*p = int32(asInt64(v))
	case *int16:
		*p = int16(asInt64(v))
	case *int8:
		*p = int8(asInt64(v))
	case *uint:
		*p = uint(asInt64(v))
	case *uint64:
		*p = uint64(asInt64(v))
	case *uint32:
		*p = uint32(asInt64(v))
	case *uint16:
		*p = uint16(asInt64(v))
	case *uint8:
		*p = uint8(asInt64(v))
	case *uintptr:
		*p = uintptr(asInt64(v))
	case *bool:
		*p = asBool(v)
	case *float64:
		*p = asFloat64(v)
	case *float32:
		*p = float32(asFloat64(v))
	case *string:
		*p = asString(v)
	case *[]rune:
		*p = []rune(asString(v))
	case *[]byte:
		*p = asBytes(v)

	case **int:
		val := int(asInt64(v))
		*p = &val
	case **int64:
		val := asInt64(v)
		*p = &val
	case **int32:
		val := int32(asInt64(v))
		*p = &val
	case **int16:
		val := int16(asInt64(v))
		*p = &val
	case **int8:
		val := int8(asInt64(v))
		*p = &val
	case **uint:
		val := uint(asInt64(v))
		*p = &val
	case **uint64:
		val := uint64(asInt64(v))
		*p = &val
	case **uint32:
		val := uint32(asInt64(v))
		*p = &val
	case **uint16:
		val := uint16(asInt64(v))
		*p = &val
	case **uint8:
		val := uint8(asInt64(v))
		*p = &val
	case **uintptr:
		val := uintptr(asInt64(v))
		*p = &val
	case **bool:
		val := asBool(v)
		*p = &val
	case **float64:
		val := asFloat64(v)
		*p = &val
	case **float32:
		val := float32(asFloat64(v))
		*p = &val
	case **string:
		val := asString(v)
		*p = &val
	case **[]rune:
		val := []rune(asString(v))
		*p = &val
	case **[]byte:
		val := asBytes(v)
		*p = &val

	case *any:
		*p = v

	default:
		return scanScalarSlow(v, res)
	}
	return res, nil
}

//go:noinline
func scanScalarSlow[T any](v driver.Value, res T) (T, error) {
	if dec, ok := any(&res).(FieldDecoder); ok {
		if err := dec.DecodeDema(v); err != nil {
			return res, err
		}
		return res, nil
	}

	val := reflect.ValueOf(&res).Elem()
	if val.Kind() == reflect.Pointer {
		if v == nil {
			return res, nil
		}
		elem := reflect.New(val.Type().Elem())
		if err := scanScalarReflect(v, elem.Elem()); err != nil {
			return res, err
		}
		val.Set(elem)
		return res, nil
	}

	if err := scanScalarReflect(v, val); err != nil {
		return res, err
	}
	return res, nil
}

func scanScalarReflect(v driver.Value, val reflect.Value) error {
	if val.CanAddr() {
		if dec, ok := val.Addr().Interface().(FieldDecoder); ok {
			return dec.DecodeDema(v)
		}
	}

	if _, ok := inspectScalarWrapper(val.Type()); ok {
		inner := val.Field(0)
		if !inner.CanSet() {
			return fmt.Errorf("scalar wrapper %s is not settable", val.Type())
		}
		return scanScalarReflect(v, inner)
	}

	switch val.Kind() {
	case reflect.Int, reflect.Int64, reflect.Int32, reflect.Int16, reflect.Int8:
		val.SetInt(asInt64(v))
	case reflect.Uint, reflect.Uint64, reflect.Uint32, reflect.Uint16, reflect.Uint8, reflect.Uintptr:
		val.SetUint(uint64(asInt64(v)))
	case reflect.Float64, reflect.Float32:
		val.SetFloat(asFloat64(v))
	case reflect.String:
		val.SetString(asString(v))
	case reflect.Bool:
		val.SetBool(asBool(v))
	case reflect.Slice:
		elemKind := val.Type().Elem().Kind()
		switch elemKind {
		case reflect.Int32:
			val.Set(reflect.ValueOf([]rune(asString(v))))
		case reflect.Uint8:
			val.SetBytes(asBytes(v))
		}
	}
	return nil
}
