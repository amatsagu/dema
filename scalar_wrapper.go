package dema

import (
	"reflect"
	"sync"
	"unsafe"
)

type scalarWrapperInfo struct {
	kind   reflect.Kind
	offset uintptr
}

type scalarWrapperCacheEntry struct {
	info scalarWrapperInfo
	ok   bool
}

var scalarWrapperCache sync.Map

func inspectScalarWrapper(typ reflect.Type) (scalarWrapperInfo, bool) {
	if cached, ok := scalarWrapperCache.Load(typ); ok {
		entry := cached.(scalarWrapperCacheEntry)
		return entry.info, entry.ok
	}

	info, ok := inspectScalarWrapperSlow(typ)
	scalarWrapperCache.Store(typ, scalarWrapperCacheEntry{info: info, ok: ok})
	return info, ok
}

func inspectScalarWrapperSlow(typ reflect.Type) (scalarWrapperInfo, bool) {
	if typ.Kind() != reflect.Struct || typ.NumField() != 1 {
		return scalarWrapperInfo{}, false
	}

	field := typ.Field(0)
	if !field.Anonymous || !field.IsExported() || !isScalarKind(field.Type.Kind()) {
		return scalarWrapperInfo{}, false
	}

	return scalarWrapperInfo{kind: field.Type.Kind(), offset: field.Offset}, true
}

func isScalarKind(kind reflect.Kind) bool {
	switch kind {
	case reflect.Int, reflect.Int64, reflect.Int32, reflect.Int16, reflect.Int8,
		reflect.Uint, reflect.Uint64, reflect.Uint32, reflect.Uint16, reflect.Uint8,
		reflect.Float64, reflect.Float32, reflect.String, reflect.Bool:
		return true
	default:
		return false
	}
}

func unwrapScalarWrapper(value any) (any, bool) {
	rv := reflect.ValueOf(value)
	for rv.IsValid() && rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil, true
		}
		rv = rv.Elem()
	}
	if !rv.IsValid() {
		return nil, true
	}
	if _, ok := inspectScalarWrapper(rv.Type()); !ok {
		return nil, false
	}

	return scalarReflectValue(rv.Field(0)), true
}

func scalarReflectValue(value reflect.Value) any {
	switch value.Kind() {
	case reflect.Int, reflect.Int64, reflect.Int32, reflect.Int16, reflect.Int8:
		v := value.Int()
		if uint64(v) < 256 {
			return boxedInt64s[v]
		}
		return v
	case reflect.Uint, reflect.Uint64, reflect.Uint32, reflect.Uint16, reflect.Uint8, reflect.Uintptr:
		v := value.Uint()
		if v < 256 {
			return boxedInt64s[v]
		}
		return int64(v)
	case reflect.Float64, reflect.Float32:
		return value.Float()
	case reflect.String:
		return value.String()
	case reflect.Bool:
		if value.Bool() {
			return boxedTrue
		}
		return boxedFalse
	default:
		return nil
	}
}

func readScalarValue(ptr unsafe.Pointer, kind reflect.Kind) any {
	switch kind {
	case reflect.Int:
		v := *(*int)(ptr)
		if uint(v) < 256 {
			return boxedInt64s[v]
		}
		return int64(v)
	case reflect.Int64:
		v := *(*int64)(ptr)
		if uint64(v) < 256 {
			return boxedInt64s[v]
		}
		return v
	case reflect.Int32:
		v := *(*int32)(ptr)
		if uint32(v) < 256 {
			return boxedInt64s[v]
		}
		return int64(v)
	case reflect.Int16:
		v := *(*int16)(ptr)
		if uint16(v) < 256 {
			return boxedInt64s[v]
		}
		return int64(v)
	case reflect.Int8:
		v := *(*int8)(ptr)
		if v >= 0 {
			return boxedInt64s[v]
		}
		return int64(v)
	case reflect.Uint:
		v := *(*uint)(ptr)
		if v < 256 {
			return boxedInt64s[v]
		}
		return int64(v)
	case reflect.Uint64:
		v := *(*uint64)(ptr)
		if v < 256 {
			return boxedInt64s[v]
		}
		return int64(v)
	case reflect.Uint32:
		v := *(*uint32)(ptr)
		if v < 256 {
			return boxedInt64s[v]
		}
		return int64(v)
	case reflect.Uint16:
		v := *(*uint16)(ptr)
		if v < 256 {
			return boxedInt64s[v]
		}
		return int64(v)
	case reflect.Uint8:
		return boxedInt64s[*(*uint8)(ptr)]
	case reflect.String:
		return *(*string)(ptr)
	case reflect.Bool:
		if *(*bool)(ptr) {
			return boxedTrue
		}
		return boxedFalse
	case reflect.Float64:
		return *(*float64)(ptr)
	case reflect.Float32:
		return float64(*(*float32)(ptr))
	default:
		return nil
	}
}

func isZeroScalarValue(ptr unsafe.Pointer, kind reflect.Kind) bool {
	switch kind {
	case reflect.Int:
		return *(*int)(ptr) == 0
	case reflect.Int64:
		return *(*int64)(ptr) == 0
	case reflect.Int32:
		return *(*int32)(ptr) == 0
	case reflect.Int16:
		return *(*int16)(ptr) == 0
	case reflect.Int8:
		return *(*int8)(ptr) == 0
	case reflect.Uint:
		return *(*uint)(ptr) == 0
	case reflect.Uint64:
		return *(*uint64)(ptr) == 0
	case reflect.Uint32:
		return *(*uint32)(ptr) == 0
	case reflect.Uint16:
		return *(*uint16)(ptr) == 0
	case reflect.Uint8:
		return *(*uint8)(ptr) == 0
	case reflect.Float64:
		return *(*float64)(ptr) == 0
	case reflect.Float32:
		return *(*float32)(ptr) == 0
	case reflect.String:
		return *(*string)(ptr) == ""
	case reflect.Bool:
		return !*(*bool)(ptr)
	default:
		return true
	}
}

func writeScalarValue(ptr unsafe.Pointer, kind reflect.Kind, value any) {
	switch kind {
	case reflect.Int:
		*(*int)(ptr) = int(asInt64(value))
	case reflect.Int64:
		*(*int64)(ptr) = asInt64(value)
	case reflect.Int32:
		*(*int32)(ptr) = int32(asInt64(value))
	case reflect.Int16:
		*(*int16)(ptr) = int16(asInt64(value))
	case reflect.Int8:
		*(*int8)(ptr) = int8(asInt64(value))
	case reflect.Uint:
		*(*uint)(ptr) = uint(asInt64(value))
	case reflect.Uint64:
		*(*uint64)(ptr) = uint64(asInt64(value))
	case reflect.Uint32:
		*(*uint32)(ptr) = uint32(asInt64(value))
	case reflect.Uint16:
		*(*uint16)(ptr) = uint16(asInt64(value))
	case reflect.Uint8:
		*(*uint8)(ptr) = uint8(asInt64(value))
	case reflect.Float64:
		*(*float64)(ptr) = asFloat64(value)
	case reflect.Float32:
		*(*float32)(ptr) = float32(asFloat64(value))
	case reflect.String:
		*(*string)(ptr) = asString(value)
	case reflect.Bool:
		*(*bool)(ptr) = asBool(value)
	}
}
