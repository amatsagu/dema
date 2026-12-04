package dema

import (
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/amatsagu/lumo"
)

var (
	encoderType   = reflect.TypeOf((*FieldEncoder)(nil)).Elem()
	decoderType   = reflect.TypeOf((*FieldDecoder)(nil)).Elem()
	runeSliceType = reflect.TypeOf([]rune(nil))
)

type rawColMapEntry struct {
	colsPtr *string
	colsLen int
	colMap  []*colInfo
}

type colInfo struct {
	typ                    reflect.Type
	name                   string
	fieldName              string
	equalSQL               string
	equalLimit1SQL         string
	countSQL               string
	deleteSQL              string
	deleteReturningAllSQL  string
	deleteReturningSelfSQL string
	quotedName             string
	singleColMap           []*colInfo
	index                  []int
	offset                 uintptr
	colIdx                 int
	kind                   reflect.Kind
	elemKind               reflect.Kind
	scanKind               reflect.Kind
	isPK                   bool
	isOmitZero             bool
	isPtr                  bool
	isRuneSlice            bool
	isEncoder              bool
	isDecoder              bool
	isScalarWrapper        bool
	scalarKind             reflect.Kind
	scalarOffset           uintptr
}

func getModelType[T any]() (reflect.Type, bool) {
	typ := reflect.TypeFor[T]()
	if typ.Kind() == reflect.Pointer {
		return typ.Elem(), true
	}
	return typ, false
}

type sqlPlan struct {
	sql  string
	cols []*colInfo
}

type insertBatchKey struct {
	mask uint64
	rows int
}

const maxCachedInsertBatchPlans = 64

type tableInfo struct {
	typ                       reflect.Type
	colByName                 map[string]*colInfo
	colByLowerName            map[string]*colInfo
	insertPlans               atomic.Pointer[map[uint64]*sqlPlan]
	insertBatchPlans          atomic.Pointer[map[insertBatchKey]*sqlPlan]
	insertReturningPlans      atomic.Pointer[map[uint64]*sqlPlan]
	upsertPlans               atomic.Pointer[map[uint64]*sqlPlan]
	updateRowPlans            atomic.Pointer[map[uint64]*sqlPlan]
	selectCache               atomic.Pointer[map[string]string]
	updateSQLCache            atomic.Pointer[map[string]string]
	fastUpdatePlans           atomic.Pointer[map[uint32]string]
	fastUpdateReturningPlans  atomic.Pointer[map[uint32]string]
	fastDeleteReturningPlans  atomic.Pointer[map[uint32]string]
	rawColMaps                atomic.Pointer[map[string]*rawColMapEntry]
	onInsert                  func(any) error
	onUpdate                  func(any) error
	onDelete                  func(any) error
	name                      string
	defaultSelectSQL          string
	defaultCountSQL           string
	returningAllColsSQL       string
	defaultInsertSQL          string
	defaultInsertReturningSQL string
	defaultUpsertSQL          string
	defaultUpdateSQL          string
	omitInsertSQL             string
	omitInsertReturningSQL    string
	omitUpsertSQL             string
	omitUpdateSQL             string
	allMask                   uint64
	omitMask                  uint64
	baseNonOmitMask           uint64
	allCols                   []*colInfo
	pkCols                    []*colInfo
	nonPkCols                 []*colInfo
	omitZeroCols              []*colInfo
	defaultInsertCols         []*colInfo
	defaultUpsertCols         []*colInfo
	defaultUpdateCols         []*colInfo
	omitInsertCols            []*colInfo
	omitUpsertCols            []*colInfo
	omitUpdateCols            []*colInfo
	cacheMu                   sync.Mutex
	selectMu                  sync.Mutex
}

func parseTag(tag string, defaultName string) (name string, isPK bool, isOmitZero bool, ignore bool) {
	if tag == "-" {
		return "", false, false, true
	}
	name = defaultName
	if tag == "" {
		return name, false, false, false
	}
	parts := strings.Split(tag, ",")
	first := strings.TrimSpace(parts[0])
	if first != "" {
		name = first
	}
	for _, opt := range parts[1:] {
		opt = strings.TrimSpace(opt)
		switch opt {
		case "pk":
			isPK = true
		case "omitzero", "omitempty":
			isOmitZero = true
		}
	}
	return name, isPK, isOmitZero, false
}

func inspectStruct(t reflect.Type, indexPrefix []int, baseOffset uintptr) []*colInfo {
	var cols []*colInfo
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}

		currIndex := append(append([]int(nil), indexPrefix...), i)
		currOffset := baseOffset + field.Offset
		tag := field.Tag.Get("db")
		defaultColName := strings.ToLower(field.Name)
		colName, isPK, isOmitZero, ignore := parseTag(tag, defaultColName)
		if ignore {
			continue
		}

		ft := field.Type
		isPtr := ft.Kind() == reflect.Pointer
		elemType := ft
		if isPtr {
			elemType = ft.Elem()
		}

		if field.Anonymous && elemType.Kind() == reflect.Struct &&
			!ft.Implements(encoderType) && !reflect.PointerTo(ft).Implements(encoderType) {
			subCols := inspectStruct(elemType, currIndex, currOffset)
			cols = append(cols, subCols...)
			continue
		}

		isEnc := ft.Implements(encoderType) || reflect.PointerTo(ft).Implements(encoderType)
		isDec := ft.Implements(decoderType) || reflect.PointerTo(ft).Implements(decoderType)
		isRunes := ft == runeSliceType || (isPtr && elemType == runeSliceType)
		scanKind := elemType.Kind()
		if isDec || isRunes || scanKind == reflect.Slice {
			scanKind = reflect.Invalid
		}

		scalarWrapper, isScalarWrapper := scalarWrapperInfo{}, false
		if !isEnc && !isDec {
			scalarWrapper, isScalarWrapper = inspectScalarWrapper(elemType)
			if isScalarWrapper {
				if isPtr {
					scanKind = reflect.Invalid
				} else {
					scanKind = scalarWrapper.kind
				}
			}
		}

		col := &colInfo{
			name:            colName,
			fieldName:       field.Name,
			index:           currIndex,
			offset:          currOffset,
			typ:             ft,
			kind:            elemType.Kind(),
			elemKind:        elemType.Kind(),
			scanKind:        scanKind,
			isPK:            isPK,
			isOmitZero:      isOmitZero,
			isPtr:           isPtr,
			isRuneSlice:     isRunes,
			isEncoder:       isEnc,
			isDecoder:       isDec,
			isScalarWrapper: isScalarWrapper,
			scalarKind:      scalarWrapper.kind,
			scalarOffset:    scalarWrapper.offset,
		}
		cols = append(cols, col)
	}
	return cols
}

func newTableInfo[T any](tableName string, onInsert, onUpdate, onDelete func(*T) error) (*tableInfo, error) {
	typ, _ := getModelType[T]()
	if typ == nil {
		return nil, lumo.WrapString("model type must be a struct").
			Include("dema_table", tableName).
			Include("dema_operation", "REGISTER").
			Include("dema_expected", "valid struct type")
	}
	if typ.Kind() != reflect.Struct {
		return nil, lumo.WrapString("model type %s must be a struct", typ.String()).
			Include("dema_table", tableName).
			Include("dema_operation", "REGISTER").
			Include("dema_expected", "struct kind")
	}

	cols := inspectStruct(typ, nil, 0)
	if len(cols) == 0 {
		return nil, lumo.WrapString("model %s has no exported fields", typ.String()).
			Include("dema_table", tableName).
			Include("dema_operation", "REGISTER").
			Include("dema_expected", "at least one column")
	}

	for i, col := range cols {
		col.colIdx = i
	}

	info := &tableInfo{
		name:           tableName,
		typ:            typ,
		allCols:        cols,
		colByName:      make(map[string]*colInfo, len(cols)),
		colByLowerName: make(map[string]*colInfo, len(cols)),
	}
	selMap := make(map[string]string)
	info.selectCache.Store(&selMap)
	updMap := make(map[string]string)
	info.updateSQLCache.Store(&updMap)
	inMap := make(map[uint64]*sqlPlan)
	info.insertPlans.Store(&inMap)
	upMap := make(map[uint64]*sqlPlan)
	info.upsertPlans.Store(&upMap)
	urMap := make(map[uint64]*sqlPlan)
	info.updateRowPlans.Store(&urMap)
	fastUpMap := make(map[uint32]string)
	info.fastUpdatePlans.Store(&fastUpMap)

	for _, col := range cols {
		info.colByName[col.name] = col
		info.colByLowerName[strings.ToLower(col.name)] = col
		if col.isPK {
			info.pkCols = append(info.pkCols, col)
		} else {
			info.nonPkCols = append(info.nonPkCols, col)
		}
	}

	var sb strings.Builder
	var retSb strings.Builder
	sb.WriteString("SELECT ")
	for i, col := range cols {
		if i > 0 {
			sb.WriteString(", ")
			retSb.WriteString(", ")
		}
		sb.WriteString(`"`)
		sb.WriteString(col.name)
		sb.WriteString(`"`)
		retSb.WriteString(`"`)
		retSb.WriteString(col.name)
		retSb.WriteString(`"`)
	}
	sb.WriteString(` FROM "`)
	sb.WriteString(tableName)
	sb.WriteString(`"`)
	info.defaultSelectSQL = sb.String()
	info.returningAllColsSQL = retSb.String()
	info.defaultCountSQL = `SELECT COUNT(*) FROM "` + tableName + `";`

	for _, col := range cols {
		col.equalSQL = info.defaultSelectSQL + ` WHERE "` + col.name + `" = ?`
		col.equalLimit1SQL = info.defaultSelectSQL + ` WHERE "` + col.name + `" = ? LIMIT 1`
		col.countSQL = `SELECT COUNT("` + col.name + `") FROM "` + tableName + `";`
		col.deleteSQL = `DELETE FROM "` + tableName + `" WHERE "` + col.name + `" = ?;`
		col.deleteReturningAllSQL = `DELETE FROM "` + tableName + `" WHERE "` + col.name + `" = ? RETURNING ` + info.returningAllColsSQL + `;`
		col.deleteReturningSelfSQL = `DELETE FROM "` + tableName + `" WHERE "` + col.name + `" = ? RETURNING "` + col.name + `";`
		col.quotedName = `"` + col.name + `"`
		col.singleColMap = []*colInfo{col}
	}

	allMask := (uint64(1) << len(cols)) - 1
	info.allMask = allMask
	info.defaultInsertSQL, info.defaultInsertCols = info.getInsertPlan(allMask)
	info.defaultInsertReturningSQL, _ = info.getInsertReturningPlan(allMask)

	if len(info.pkCols) > 0 {
		info.defaultUpsertSQL, info.defaultUpsertCols = info.getUpsertPlan(allMask)
		info.defaultUpdateSQL, info.defaultUpdateCols = info.getUpdateRowPlan(allMask)
	}

	var omitMask uint64
	for i, col := range cols {
		if !col.isOmitZero {
			omitMask |= (uint64(1) << i)
		} else {
			info.omitZeroCols = append(info.omitZeroCols, col)
		}
	}
	info.baseNonOmitMask = omitMask
	info.omitMask = omitMask
	if omitMask != allMask {
		info.omitInsertSQL, info.omitInsertCols = info.getInsertPlan(omitMask)
		info.omitInsertReturningSQL, _ = info.getInsertReturningPlan(omitMask)
		if len(info.pkCols) > 0 {
			info.omitUpsertSQL, info.omitUpsertCols = info.getUpsertPlan(omitMask)
			info.omitUpdateSQL, info.omitUpdateCols = info.getUpdateRowPlan(omitMask)
		}
	}

	if onInsert != nil {
		info.onInsert = func(v any) error {
			return onInsert(v.(*T))
		}
	}
	if onUpdate != nil {
		info.onUpdate = func(v any) error {
			if v == nil {
				return onUpdate(nil)
			}
			return onUpdate(v.(*T))
		}
	}
	if onDelete != nil {
		info.onDelete = func(v any) error {
			if v == nil {
				return onDelete(nil)
			}
			return onDelete(v.(*T))
		}
	}

	return info, nil
}

var (
	adHocTableCache  sync.Map
	globalTableNames sync.Map
)

func getAdHocTableInfo(typ reflect.Type) (*tableInfo, error) {
	if typ == nil {
		return nil, lumo.WrapString("nil model type").
			Include("dema_type", "<nil>").
			Include("dema_operation", "LOOKUP").
			Include("dema_expected", "valid struct type")
	}
	if v, ok := adHocTableCache.Load(typ); ok {
		return v.(*tableInfo), nil
	}
	cols := inspectStruct(typ, nil, 0)
	var tableName string
	if name, ok := globalTableNames.Load(typ); ok {
		tableName = name.(string)
	} else {
		tableName = strings.ToLower(typ.Name())
		if !strings.HasSuffix(tableName, "s") {
			tableName += "s"
		}
	}
	info := &tableInfo{
		name:            tableName,
		typ:             typ,
		allCols:         cols,
		colByName:       make(map[string]*colInfo, len(cols)),
		colByLowerName:  make(map[string]*colInfo, len(cols)),
		defaultCountSQL: `SELECT COUNT(*) FROM "` + tableName + `";`,
	}
	var retSb strings.Builder
	for i, col := range cols {
		if i > 0 {
			retSb.WriteString(", ")
		}
		retSb.WriteString(`"`)
		retSb.WriteString(col.name)
		retSb.WriteString(`"`)
		info.colByName[col.name] = col
		info.colByLowerName[strings.ToLower(col.name)] = col
		col.countSQL = `SELECT COUNT("` + col.name + `") FROM "` + tableName + `";`
		col.deleteSQL = `DELETE FROM "` + tableName + `" WHERE "` + col.name + `" = ?;`
		col.quotedName = `"` + col.name + `"`
		col.singleColMap = []*colInfo{col}
	}
	info.returningAllColsSQL = retSb.String()
	for _, col := range cols {
		col.deleteReturningAllSQL = `DELETE FROM "` + tableName + `" WHERE "` + col.name + `" = ? RETURNING ` + info.returningAllColsSQL + `;`
		col.deleteReturningSelfSQL = `DELETE FROM "` + tableName + `" WHERE "` + col.name + `" = ? RETURNING "` + col.name + `";`
	}
	allMask := (uint64(1) << len(cols)) - 1
	info.allMask = allMask
	info.baseNonOmitMask = allMask
	info.omitMask = allMask
	info.defaultInsertSQL, info.defaultInsertCols = info.getInsertPlan(allMask)
	info.defaultInsertReturningSQL, _ = info.getInsertReturningPlan(allMask)
	adHocTableCache.Store(typ, info)
	return info, nil
}

func (t *tableInfo) getNonZeroColMask(p unsafe.Pointer) uint64 {
	if len(t.omitZeroCols) == 0 {
		return t.allMask
	}
	mask := t.baseNonOmitMask
	for _, col := range t.omitZeroCols {
		i := col.colIdx
		fieldPtr := unsafe.Add(p, col.offset)
		if col.isPtr {
			if *(*unsafe.Pointer)(fieldPtr) != nil {
				mask |= (uint64(1) << i)
			}
			continue
		}
		if col.isScalarWrapper {
			if !isZeroScalarValue(unsafe.Add(fieldPtr, col.scalarOffset), col.scalarKind) {
				mask |= (uint64(1) << i)
			}
			continue
		}
		switch col.kind {
		case reflect.Int:
			if *(*int)(fieldPtr) != 0 {
				mask |= (uint64(1) << i)
			}
		case reflect.Int64:
			if *(*int64)(fieldPtr) != 0 {
				mask |= (uint64(1) << i)
			}
		case reflect.Int32:
			if *(*int32)(fieldPtr) != 0 {
				mask |= (uint64(1) << i)
			}
		case reflect.Int16:
			if *(*int16)(fieldPtr) != 0 {
				mask |= (uint64(1) << i)
			}
		case reflect.Int8:
			if *(*int8)(fieldPtr) != 0 {
				mask |= (uint64(1) << i)
			}
		case reflect.Uint:
			if *(*uint)(fieldPtr) != 0 {
				mask |= (uint64(1) << i)
			}
		case reflect.Uint64:
			if *(*uint64)(fieldPtr) != 0 {
				mask |= (uint64(1) << i)
			}
		case reflect.Uint32:
			if *(*uint32)(fieldPtr) != 0 {
				mask |= (uint64(1) << i)
			}
		case reflect.Uint16:
			if *(*uint16)(fieldPtr) != 0 {
				mask |= (uint64(1) << i)
			}
		case reflect.Uint8:
			if *(*uint8)(fieldPtr) != 0 {
				mask |= (uint64(1) << i)
			}
		case reflect.String:
			if *(*string)(fieldPtr) != "" {
				mask |= (uint64(1) << i)
			}
		case reflect.Bool:
			if *(*bool)(fieldPtr) {
				mask |= (uint64(1) << i)
			}
		case reflect.Float64:
			if *(*float64)(fieldPtr) != 0 {
				mask |= (uint64(1) << i)
			}
		case reflect.Float32:
			if *(*float32)(fieldPtr) != 0 {
				mask |= (uint64(1) << i)
			}
		default:
			mask |= (uint64(1) << i)
		}
	}
	return mask
}

func (t *tableInfo) getInsertBatchPlan(mask uint64, rows int) (string, []*colInfo) {
	if mask == 0 || rows <= 0 {
		return "", nil
	}
	key := insertBatchKey{mask: mask, rows: rows}
	if p := t.insertBatchPlans.Load(); p != nil {
		if plan, ok := (*p)[key]; ok {
			return plan.sql, plan.cols
		}
	}
	return t.buildInsertBatchPlanSlow(key)
}

//go:noinline
func (t *tableInfo) buildInsertBatchPlanSlow(key insertBatchKey) (string, []*colInfo) {
	t.cacheMu.Lock()
	defer t.cacheMu.Unlock()

	p := t.insertBatchPlans.Load()
	var current map[insertBatchKey]*sqlPlan
	if p != nil {
		current = *p
		if plan, ok := current[key]; ok {
			return plan.sql, plan.cols
		}
	}

	var activeCols []*colInfo
	for i, col := range t.allCols {
		if (key.mask & (uint64(1) << i)) != 0 {
			activeCols = append(activeCols, col)
		}
	}
	if len(activeCols) == 0 {
		return "", nil
	}

	var sb strings.Builder
	sb.Grow(96 + len(activeCols)*8 + key.rows*len(activeCols)*3)
	sb.WriteString(`INSERT INTO "`)
	sb.WriteString(t.name)
	sb.WriteString(`" (`)
	for i, col := range activeCols {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(`"`)
		sb.WriteString(col.name)
		sb.WriteString(`"`)
	}
	sb.WriteString(") VALUES ")
	for r := 0; r < key.rows; r++ {
		if r > 0 {
			sb.WriteString(", ")
		}
		sb.WriteByte('(')
		for i := range activeCols {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteByte('?')
		}
		sb.WriteByte(')')
	}
	sb.WriteByte(';')

	sql := sb.String()
	plan := &sqlPlan{sql: sql, cols: activeCols}
	if len(current) < maxCachedInsertBatchPlans {
		newMap := make(map[insertBatchKey]*sqlPlan, len(current)+1)
		for k, v := range current {
			newMap[k] = v
		}
		newMap[key] = plan
		t.insertBatchPlans.Store(&newMap)
	}
	return sql, activeCols
}

func (t *tableInfo) getInsertPlan(mask uint64) (string, []*colInfo) {
	if mask == t.allMask && t.defaultInsertSQL != "" {
		return t.defaultInsertSQL, t.defaultInsertCols
	}
	if mask == t.omitMask && t.omitInsertSQL != "" {
		return t.omitInsertSQL, t.omitInsertCols
	}

	if p := t.insertPlans.Load(); p != nil {
		if plan, ok := (*p)[mask]; ok {
			return plan.sql, plan.cols
		}
	}

	return t.buildInsertPlanSlow(mask)
}

//go:noinline
func (t *tableInfo) buildInsertPlanSlow(mask uint64) (string, []*colInfo) {
	t.cacheMu.Lock()
	defer t.cacheMu.Unlock()
	p := t.insertPlans.Load()
	var current map[uint64]*sqlPlan
	if p != nil {
		current = *p
		if plan, ok := current[mask]; ok {
			return plan.sql, plan.cols
		}
	}

	var activeCols []*colInfo
	for i, col := range t.allCols {
		if (mask & (uint64(1) << i)) != 0 {
			activeCols = append(activeCols, col)
		}
	}

	var sb strings.Builder
	sb.WriteString(`INSERT INTO "`)
	sb.WriteString(t.name)
	if len(activeCols) == 0 {
		sb.WriteString(`" DEFAULT VALUES;`)
	} else {
		sb.WriteString(`" (`)
		for i, col := range activeCols {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(`"`)
			sb.WriteString(col.name)
			sb.WriteString(`"`)
		}
		sb.WriteString(") VALUES (")
		for i := range activeCols {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString("?")
		}
		sb.WriteString(");")
	}

	sql := sb.String()
	plan := &sqlPlan{sql: sql, cols: activeCols}
	newMap := make(map[uint64]*sqlPlan, len(current)+1)
	for k, v := range current {
		newMap[k] = v
	}
	newMap[mask] = plan
	t.insertPlans.Store(&newMap)
	return sql, activeCols
}

func (t *tableInfo) getInsertReturningPlan(mask uint64) (string, []*colInfo) {
	if mask == t.allMask && t.defaultInsertReturningSQL != "" {
		return t.defaultInsertReturningSQL, t.defaultInsertCols
	}
	if mask == t.omitMask && t.omitInsertReturningSQL != "" {
		return t.omitInsertReturningSQL, t.omitInsertCols
	}

	if p := t.insertReturningPlans.Load(); p != nil {
		if plan, ok := (*p)[mask]; ok {
			return plan.sql, plan.cols
		}
	}

	return t.buildInsertReturningPlanSlow(mask)
}

//go:noinline
func (t *tableInfo) buildInsertReturningPlanSlow(mask uint64) (string, []*colInfo) {
	t.cacheMu.Lock()
	defer t.cacheMu.Unlock()
	p := t.insertReturningPlans.Load()
	var current map[uint64]*sqlPlan
	if p != nil {
		current = *p
		if plan, ok := current[mask]; ok {
			return plan.sql, plan.cols
		}
	}

	var activeCols []*colInfo
	for i, col := range t.allCols {
		if (mask & (uint64(1) << i)) != 0 {
			activeCols = append(activeCols, col)
		}
	}

	var sb strings.Builder
	sb.WriteString(`INSERT INTO "`)
	sb.WriteString(t.name)
	if len(activeCols) == 0 {
		sb.WriteString(`" DEFAULT VALUES RETURNING `)
		sb.WriteString(t.returningAllColsSQL)
		sb.WriteString(`;`)
	} else {
		sb.WriteString(`" (`)
		for i, col := range activeCols {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(`"`)
			sb.WriteString(col.name)
			sb.WriteString(`"`)
		}
		sb.WriteString(") VALUES (")
		for i := range activeCols {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString("?")
		}
		sb.WriteString(") RETURNING ")
		sb.WriteString(t.returningAllColsSQL)
		sb.WriteString(";")
	}

	sql := sb.String()
	plan := &sqlPlan{sql: sql, cols: activeCols}
	newMap := make(map[uint64]*sqlPlan, len(current)+1)
	for k, v := range current {
		newMap[k] = v
	}
	newMap[mask] = plan
	t.insertReturningPlans.Store(&newMap)
	return sql, activeCols
}

func (t *tableInfo) getUpsertPlan(mask uint64) (string, []*colInfo) {
	if mask == t.allMask && t.defaultUpsertSQL != "" {
		return t.defaultUpsertSQL, t.defaultUpsertCols
	}
	if mask == t.omitMask && t.omitUpsertSQL != "" {
		return t.omitUpsertSQL, t.omitUpsertCols
	}

	if p := t.upsertPlans.Load(); p != nil {
		if plan, ok := (*p)[mask]; ok {
			return plan.sql, plan.cols
		}
	}

	return t.buildUpsertPlanSlow(mask)
}

//go:noinline
func (t *tableInfo) buildUpsertPlanSlow(mask uint64) (string, []*colInfo) {
	t.cacheMu.Lock()
	defer t.cacheMu.Unlock()
	p := t.upsertPlans.Load()
	var current map[uint64]*sqlPlan
	if p != nil {
		current = *p
		if plan, ok := current[mask]; ok {
			return plan.sql, plan.cols
		}
	}

	var activeCols []*colInfo
	for i, col := range t.allCols {
		if (mask & (uint64(1) << i)) != 0 {
			activeCols = append(activeCols, col)
		}
	}

	var sb strings.Builder
	sb.WriteString(`INSERT INTO "`)
	sb.WriteString(t.name)
	if len(activeCols) == 0 {
		sb.WriteString(`" DEFAULT VALUES;`)
	} else {
		sb.WriteString(`" (`)
		for i, col := range activeCols {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(`"`)
			sb.WriteString(col.name)
			sb.WriteString(`"`)
		}
		sb.WriteString(") VALUES (")
		for i := range activeCols {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString("?")
		}
		sb.WriteString(") ON CONFLICT (")
		for i, pk := range t.pkCols {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(`"`)
			sb.WriteString(pk.name)
			sb.WriteString(`"`)
		}
		sb.WriteString(")")

		var updateCols []*colInfo
		for _, col := range activeCols {
			if !col.isPK {
				updateCols = append(updateCols, col)
			}
		}

		if len(updateCols) == 0 {
			sb.WriteString(" DO NOTHING;")
		} else {
			sb.WriteString(" DO UPDATE SET ")
			for i, col := range updateCols {
				if i > 0 {
					sb.WriteString(", ")
				}
				sb.WriteString(`"`)
				sb.WriteString(col.name)
				sb.WriteString(`" = excluded."`)
				sb.WriteString(col.name)
				sb.WriteString(`"`)
			}
			sb.WriteString(";")
		}
	}

	sql := sb.String()
	plan := &sqlPlan{sql: sql, cols: activeCols}
	newMap := make(map[uint64]*sqlPlan, len(current)+1)
	for k, v := range current {
		newMap[k] = v
	}
	newMap[mask] = plan
	t.upsertPlans.Store(&newMap)
	return sql, activeCols
}

func (t *tableInfo) getUpdateRowPlan(mask uint64) (string, []*colInfo) {
	if mask == t.allMask && t.defaultUpdateSQL != "" {
		return t.defaultUpdateSQL, t.defaultUpdateCols
	}
	if mask == t.omitMask && t.omitUpdateSQL != "" {
		return t.omitUpdateSQL, t.omitUpdateCols
	}

	if p := t.updateRowPlans.Load(); p != nil {
		if plan, ok := (*p)[mask]; ok {
			return plan.sql, plan.cols
		}
	}

	return t.buildUpdateRowPlanSlow(mask)
}

//go:noinline
func (t *tableInfo) buildUpdateRowPlanSlow(mask uint64) (string, []*colInfo) {
	t.cacheMu.Lock()
	defer t.cacheMu.Unlock()
	p := t.updateRowPlans.Load()
	var current map[uint64]*sqlPlan
	if p != nil {
		current = *p
		if plan, ok := current[mask]; ok {
			return plan.sql, plan.cols
		}
	}

	var setCols []*colInfo
	for _, col := range t.nonPkCols {
		if (mask & (uint64(1) << col.colIdx)) != 0 {
			setCols = append(setCols, col)
		}
	}
	if len(setCols) == 0 {
		return "", nil
	}

	var sb strings.Builder
	sb.WriteString(`UPDATE "`)
	sb.WriteString(t.name)
	sb.WriteString(`" SET `)
	for i, col := range setCols {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(`"`)
		sb.WriteString(col.name)
		sb.WriteString(`" = ?`)
	}
	sb.WriteString(" WHERE ")
	for i, pk := range t.pkCols {
		if i > 0 {
			sb.WriteString(" AND ")
		}
		sb.WriteString(`"`)
		sb.WriteString(pk.name)
		sb.WriteString(`" = ?`)
	}
	sb.WriteString(";")

	fullCols := make([]*colInfo, len(setCols)+len(t.pkCols))
	copy(fullCols, setCols)
	copy(fullCols[len(setCols):], t.pkCols)

	sql := sb.String()
	plan := &sqlPlan{sql: sql, cols: fullCols}
	newMap := make(map[uint64]*sqlPlan, len(current)+1)
	for k, v := range current {
		newMap[k] = v
	}
	newMap[mask] = plan
	t.updateRowPlans.Store(&newMap)
	return sql, fullCols
}

func (t *tableInfo) cachedSelectSQL(b []byte) string {
	if p := t.selectCache.Load(); p != nil {
		return (*p)[string(b)]
	}
	return ""
}

func (t *tableInfo) getSelectSQL(b []byte) string {
	if sql := t.cachedSelectSQL(b); sql != "" {
		return sql
	}
	return t.buildSelectSQLSlow(b)
}

//go:noinline
func (t *tableInfo) buildSelectSQLSlow(b []byte) string {
	key := string(b)
	t.selectMu.Lock()
	defer t.selectMu.Unlock()
	p := t.selectCache.Load()
	var current map[string]string
	if p != nil {
		current = *p
	}
	if sql, ok := current[key]; ok {
		return sql
	}
	newMap := make(map[string]string, len(current)+1)
	for k, v := range current {
		newMap[k] = v
	}
	newMap[key] = key
	t.selectCache.Store(&newMap)
	return key
}

func (t *tableInfo) getUpdateSQL(qb *queryBuffer) string {
	if p := t.updateSQLCache.Load(); p != nil {
		if sql := (*p)[string(qb.buf)]; sql != "" {
			return sql
		}
	}
	return t.buildUpdateSQLSlow(qb.buf)
}

//go:noinline
func (t *tableInfo) buildUpdateSQLSlow(b []byte) string {
	key := string(b)
	t.cacheMu.Lock()
	defer t.cacheMu.Unlock()
	p := t.updateSQLCache.Load()
	var current map[string]string
	if p != nil {
		current = *p
	}
	if sql, ok := current[key]; ok {
		return sql
	}
	newMap := make(map[string]string, len(current)+1)
	for k, v := range current {
		newMap[k] = v
	}
	newMap[key] = key
	t.updateSQLCache.Store(&newMap)
	return key
}

// findCol avoids map hashing on typical structs (<= 12 columns) by scanning contiguous allCols.
func (t *tableInfo) findCol(name string) *colInfo {
	if len(t.allCols) <= 12 {
		for _, col := range t.allCols {
			if col.name == name {
				return col
			}
		}
		return nil
	}
	return t.colByName[name]
}

func (t *tableInfo) getFastUpdateEqualSQL(numSets uint8, col0Name, col1Name, eqColName string) string {
	c0 := t.findCol(col0Name)
	if c0 == nil {
		return ""
	}
	cEq := t.findCol(eqColName)
	if cEq == nil {
		return ""
	}
	var key uint32
	switch numSets {
	case 1:
		key = uint32(c0.colIdx) | (uint32(cEq.colIdx) << 16) | (1 << 24)
	case 2:
		c1 := t.findCol(col1Name)
		if c1 == nil {
			return ""
		}
		key = uint32(c0.colIdx) | (uint32(c1.colIdx) << 8) | (uint32(cEq.colIdx) << 16) | (2 << 24)
	default:
		return ""
	}

	if p := t.fastUpdatePlans.Load(); p != nil {
		if sql, ok := (*p)[key]; ok {
			return sql
		}
	}

	return t.buildFastUpdateEqualSlow(key, col0Name, col1Name, eqColName, numSets)
}

//go:noinline
func (t *tableInfo) buildFastUpdateEqualSlow(key uint32, col0Name, col1Name, eqColName string, numSets uint8) string {
	t.cacheMu.Lock()
	defer t.cacheMu.Unlock()
	p := t.fastUpdatePlans.Load()
	var current map[uint32]string
	if p != nil {
		current = *p
	}
	if sql, ok := current[key]; ok {
		return sql
	}

	var sb strings.Builder
	sb.WriteString(`UPDATE "`)
	sb.WriteString(t.name)
	sb.WriteString(`" SET "`)
	sb.WriteString(col0Name)
	sb.WriteString(`" = ?`)
	if numSets == 2 {
		sb.WriteString(`, "`)
		sb.WriteString(col1Name)
		sb.WriteString(`" = ?`)
	}
	sb.WriteString(` WHERE "`)
	sb.WriteString(eqColName)
	sb.WriteString(`" = ?;`)

	sql := sb.String()
	newMap := make(map[uint32]string, len(current)+1)
	for k, v := range current {
		newMap[k] = v
	}
	newMap[key] = sql
	t.fastUpdatePlans.Store(&newMap)
	return sql
}

func (t *tableInfo) getFastUpdateReturningEqualSQL(numSets uint8, col0Name, col1Name, eqColName string) string {
	c0 := t.findCol(col0Name)
	if c0 == nil {
		return ""
	}
	cEq := t.findCol(eqColName)
	if cEq == nil {
		return ""
	}
	var key uint32
	switch numSets {
	case 1:
		key = uint32(c0.colIdx) | (uint32(cEq.colIdx) << 16) | (1 << 24)
	case 2:
		c1 := t.findCol(col1Name)
		if c1 == nil {
			return ""
		}
		key = uint32(c0.colIdx) | (uint32(c1.colIdx) << 8) | (uint32(cEq.colIdx) << 16) | (2 << 24)
	default:
		return ""
	}

	if p := t.fastUpdateReturningPlans.Load(); p != nil {
		if sql, ok := (*p)[key]; ok {
			return sql
		}
	}

	return t.buildFastUpdateReturningEqualSlow(key, col0Name, col1Name, eqColName, numSets)
}

//go:noinline
func (t *tableInfo) buildFastUpdateReturningEqualSlow(key uint32, col0Name, col1Name, eqColName string, numSets uint8) string {
	t.cacheMu.Lock()
	defer t.cacheMu.Unlock()
	p := t.fastUpdateReturningPlans.Load()
	var current map[uint32]string
	if p != nil {
		current = *p
	}
	if sql, ok := current[key]; ok {
		return sql
	}

	var sb strings.Builder
	sb.WriteString(`UPDATE "`)
	sb.WriteString(t.name)
	sb.WriteString(`" SET "`)
	sb.WriteString(col0Name)
	sb.WriteString(`" = ?`)
	if numSets == 2 {
		sb.WriteString(`, "`)
		sb.WriteString(col1Name)
		sb.WriteString(`" = ?`)
	}
	sb.WriteString(` WHERE "`)
	sb.WriteString(eqColName)
	sb.WriteString(`" = ? RETURNING `)
	sb.WriteString(t.returningAllColsSQL)
	sb.WriteString(`;`)

	sql := sb.String()
	newMap := make(map[uint32]string, len(current)+1)
	for k, v := range current {
		newMap[k] = v
	}
	newMap[key] = sql
	t.fastUpdateReturningPlans.Store(&newMap)
	return sql
}

func (t *tableInfo) getFastDeleteReturningSQL(whereCol, retCol *colInfo) string {
	key := uint32(whereCol.colIdx) | (uint32(retCol.colIdx) << 16)
	if p := t.fastDeleteReturningPlans.Load(); p != nil {
		if sql, ok := (*p)[key]; ok {
			return sql
		}
	}
	return t.buildFastDeleteReturningSlow(key, whereCol.name, retCol.name)
}

//go:noinline
func (t *tableInfo) buildFastDeleteReturningSlow(key uint32, whereColName, retColName string) string {
	t.cacheMu.Lock()
	defer t.cacheMu.Unlock()
	p := t.fastDeleteReturningPlans.Load()
	var current map[uint32]string
	if p != nil {
		current = *p
	}
	if sql, ok := current[key]; ok {
		return sql
	}
	sql := `DELETE FROM "` + t.name + `" WHERE "` + whereColName + `" = ? RETURNING "` + retColName + `";`
	newMap := make(map[uint32]string, len(current)+1)
	for k, v := range current {
		newMap[k] = v
	}
	newMap[key] = sql
	t.fastDeleteReturningPlans.Store(&newMap)
	return sql
}

func (t *tableInfo) buildRawColMap(cols []string) []*colInfo {
	colMap := make([]*colInfo, len(cols))
	for i, colName := range cols {
		if col, ok := t.colByName[colName]; ok {
			colMap[i] = col
		} else if col, ok := t.colByLowerName[strings.ToLower(colName)]; ok {
			colMap[i] = col
		}
	}
	return colMap
}

func (t *tableInfo) getRawColMap(sql string, cols []string, cache bool) []*colInfo {
	if !cache {
		return t.buildRawColMap(cols)
	}
	colsPtr := unsafe.SliceData(cols)
	colsLen := len(cols)
	if p := t.rawColMaps.Load(); p != nil {
		if entry, ok := (*p)[sql]; ok && entry.colsPtr == colsPtr && entry.colsLen == colsLen {
			return entry.colMap
		}
	}
	return t.buildRawColMapSlow(sql, cols, colsPtr, colsLen)
}

//go:noinline
func (t *tableInfo) buildRawColMapSlow(sql string, cols []string, colsPtr *string, colsLen int) []*colInfo {
	colMap := t.buildRawColMap(cols)
	t.cacheMu.Lock()
	defer t.cacheMu.Unlock()
	p := t.rawColMaps.Load()
	var current map[string]*rawColMapEntry
	if p != nil {
		current = *p
		if entry, ok := current[sql]; ok && entry.colsPtr == colsPtr && entry.colsLen == colsLen {
			return entry.colMap
		}
	}
	newMap := make(map[string]*rawColMapEntry, len(current)+1)
	for k, v := range current {
		newMap[k] = v
	}
	newMap[sql] = &rawColMapEntry{
		colsPtr: colsPtr,
		colsLen: colsLen,
		colMap:  colMap,
	}
	t.rawColMaps.Store(&newMap)
	return colMap
}

func (col *colInfo) extractValue(base unsafe.Pointer) (any, error) {
	fieldPtr := unsafe.Add(base, col.offset)

	if col.isScalarWrapper {
		if col.isPtr {
			ptr := *(*unsafe.Pointer)(fieldPtr)
			if ptr == nil {
				return nil, nil
			}
			return readScalarValue(unsafe.Add(ptr, col.scalarOffset), col.scalarKind), nil
		}
		return readScalarValue(unsafe.Add(fieldPtr, col.scalarOffset), col.scalarKind), nil
	}

	if col.isPtr {
		ptr := *(*unsafe.Pointer)(fieldPtr)
		if ptr == nil {
			return nil, nil
		}
		if col.isEncoder {
			enc := reflect.NewAt(col.typ, fieldPtr).Elem().Interface().(FieldEncoder)
			v, err := enc.EncodeDema()
			if err != nil {
				return nil, err
			}
			return encodeDriverValue(v), nil
		}
		if col.isRuneSlice {
			return string(*(*[]rune)(ptr)), nil
		}
		switch col.elemKind {
		case reflect.String:
			return *(*string)(ptr), nil
		case reflect.Int:
			v := *(*int)(ptr)
			if uint(v) < 256 {
				return boxedInt64s[v], nil
			}
			return int64(v), nil
		case reflect.Int64:
			v := *(*int64)(ptr)
			if uint64(v) < 256 {
				return boxedInt64s[v], nil
			}
			return v, nil
		case reflect.Int32:
			v := *(*int32)(ptr)
			if uint32(v) < 256 {
				return boxedInt64s[v], nil
			}
			return int64(v), nil
		case reflect.Int16:
			v := *(*int16)(ptr)
			if uint16(v) < 256 {
				return boxedInt64s[v], nil
			}
			return int64(v), nil
		case reflect.Int8:
			v := *(*int8)(ptr)
			if v >= 0 {
				return boxedInt64s[v], nil
			}
			return int64(v), nil
		case reflect.Uint:
			v := *(*uint)(ptr)
			if v < 256 {
				return boxedInt64s[v], nil
			}
			return int64(v), nil
		case reflect.Uint64:
			v := *(*uint64)(ptr)
			if v < 256 {
				return boxedInt64s[v], nil
			}
			return int64(v), nil
		case reflect.Uint32:
			v := *(*uint32)(ptr)
			if v < 256 {
				return boxedInt64s[v], nil
			}
			return int64(v), nil
		case reflect.Uint16:
			v := *(*uint16)(ptr)
			if v < 256 {
				return boxedInt64s[v], nil
			}
			return int64(v), nil
		case reflect.Uint8:
			return boxedInt64s[*(*uint8)(ptr)], nil
		case reflect.Bool:
			if *(*bool)(ptr) {
				return boxedTrue, nil
			}
			return boxedFalse, nil
		case reflect.Float64:
			return *(*float64)(ptr), nil
		case reflect.Float32:
			return float64(*(*float32)(ptr)), nil
		default:
			return encodeDriverValue(reflect.NewAt(col.typ, fieldPtr).Elem().Interface()), nil
		}
	}

	if col.isEncoder {
		enc := reflect.NewAt(col.typ, fieldPtr).Interface().(FieldEncoder)
		v, err := enc.EncodeDema()
		if err != nil {
			return nil, err
		}
		return encodeDriverValue(v), nil
	}

	if col.isRuneSlice {
		return string(*(*[]rune)(fieldPtr)), nil
	}

	switch col.kind {
	case reflect.Int:
		v := *(*int)(fieldPtr)
		if uint(v) < 256 {
			return boxedInt64s[v], nil
		}
		return int64(v), nil
	case reflect.Int64:
		v := *(*int64)(fieldPtr)
		if uint64(v) < 256 {
			return boxedInt64s[v], nil
		}
		return v, nil
	case reflect.Int32:
		v := *(*int32)(fieldPtr)
		if uint32(v) < 256 {
			return boxedInt64s[v], nil
		}
		return int64(v), nil
	case reflect.Int16:
		v := *(*int16)(fieldPtr)
		if uint16(v) < 256 {
			return boxedInt64s[v], nil
		}
		return int64(v), nil
	case reflect.Int8:
		v := *(*int8)(fieldPtr)
		if v >= 0 {
			return boxedInt64s[v], nil
		}
		return int64(v), nil
	case reflect.Uint:
		v := *(*uint)(fieldPtr)
		if v < 256 {
			return boxedInt64s[v], nil
		}
		return int64(v), nil
	case reflect.Uint64:
		v := *(*uint64)(fieldPtr)
		if v < 256 {
			return boxedInt64s[v], nil
		}
		return int64(v), nil
	case reflect.Uint32:
		v := *(*uint32)(fieldPtr)
		if v < 256 {
			return boxedInt64s[v], nil
		}
		return int64(v), nil
	case reflect.Uint16:
		v := *(*uint16)(fieldPtr)
		if v < 256 {
			return boxedInt64s[v], nil
		}
		return int64(v), nil
	case reflect.Uint8:
		v := *(*uint8)(fieldPtr)
		return boxedInt64s[v], nil
	case reflect.Bool:
		if *(*bool)(fieldPtr) {
			return boxedTrue, nil
		}
		return boxedFalse, nil
	case reflect.Float64:
		return *(*float64)(fieldPtr), nil
	case reflect.Float32:
		return float64(*(*float32)(fieldPtr)), nil
	case reflect.String:
		return *(*string)(fieldPtr), nil
	default:
		return encodeDriverValue(reflect.NewAt(col.typ, fieldPtr).Elem().Interface()), nil
	}
}
