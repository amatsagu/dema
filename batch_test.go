package dema

import (
	"context"
	"database/sql/driver"
	"reflect"
	"strings"
	"testing"
)

func TestValueConditions(t *testing.T) {
	tests := []struct {
		name string
		cond Condition
		sql  string
		args int
	}{
		{name: "value", cond: Value(UserField.ID, 0), sql: "id = 0"},
		{name: "not value", cond: NotValue(UserField.ID, 0), sql: "id != 0"},
		{name: "string quote", cond: Value(NewField[User, string]("name"), "O'Reilly"), sql: `name = 'O''Reilly'`},
		{name: "nil", cond: NotValue(NewField[User, *string]("bio"), nil), sql: "bio IS NOT NULL"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			sql, args := ConditionSQL(test.cond)
			if sql != test.sql || len(args) != test.args {
				t.Fatalf("unexpected sql: %q, args: %+v", sql, args)
			}
		})
	}
}

func TestInsertIntoRunBatch(t *testing.T) {
	db := setupTestDB(t)
	defer func() { _ = db.Close() }()
	ctx := context.Background()

	dbRows := []User{
		{ID: 301, Name: "BatchDB1", Age: 21, Active: true},
		{ID: 302, Name: "BatchDB2", Age: 22, Active: false},
	}
	if err := db.InsertInto(dbRows...).RunBatch(ctx, true); err != nil {
		t.Fatalf("db InsertInto.RunBatch: %v", err)
	}

	txRows := []User{
		{ID: 303, Name: "BatchTx1", Age: 23, Active: true},
		{ID: 304, Name: "BatchTx2", Age: 24, Active: false},
	}
	tx, err := db.Transaction(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := tx.InsertInto(txRows...).RunBatch(true); err != nil {
		t.Fatalf("tx InsertInto.RunBatch: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	rows, err := db.Select[User]().
		Where(Within(UserField.ID, 301, 302, 303, 304)).
		OrderBy(UserField.ID, Asc).
		Run(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 || rows[0].Name != "BatchDB1" || rows[3].Name != "BatchTx2" {
		t.Fatalf("unexpected batch rows: %+v", rows)
	}
}

func TestInsertIntoRunBatchHookAndMixedMasks(t *testing.T) {
	db, err := Open(":memory:", 2)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()

	type HookRow struct {
		ID   int    `db:"id,pk,omitzero"`
		Name string `db:"name"`
	}

	hooks := 0
	db.Table[HookRow]("hook_rows", func(row *HookRow) error {
		hooks++
		row.Name += "!"
		return nil
	}, nil, nil)
	if err := db.RawExecute(ctx, `CREATE TABLE hook_rows (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL);`, false); err != nil {
		t.Fatal(err)
	}

	rows := []HookRow{{Name: "batch"}, {Name: "hook"}}
	if err := db.InsertInto(rows...).RunBatch(ctx, true); err != nil {
		t.Fatalf("hooked batch: %v", err)
	}
	if hooks != len(rows) {
		t.Fatalf("hooks = %d, want %d", hooks, len(rows))
	}

	got, err := db.Select[HookRow]().OrderBy(Field[HookRow, int]{Name: "id"}, Asc).Run(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "batch!" || got[1].Name != "hook!" {
		t.Fatalf("hooked rows = %+v", got)
	}

	// Mixed omitzero masks (one explicit ID, one auto ID) must still insert.
	mixed := []HookRow{{ID: 500, Name: "explicit"}, {Name: "auto"}}
	if err := db.InsertInto(mixed...).RunBatch(ctx, true); err != nil {
		t.Fatalf("mixed-mask batch: %v", err)
	}
	got, err = db.Select[HookRow]().Run(ctx, true)
	if err != nil || len(got) != 4 {
		t.Fatalf("mixed-mask rows = %+v, err=%v", got, err)
	}
}

func TestNotValueUsesPartialIndex(t *testing.T) {
	db, err := Open(":memory:", 2)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()

	type IndexedRow struct {
		ServerID       int64 `db:"server_id,pk"`
		RequiredUserID int64 `db:"required_user_id"`
		RoleID         int64 `db:"role_id"`
	}
	db.Table[IndexedRow]("indexed_rows", nil, nil, nil)
	if err := db.RawExecute(ctx, `CREATE TABLE indexed_rows (server_id INTEGER, required_user_id INTEGER, role_id INTEGER, PRIMARY KEY (server_id, role_id));`, false); err != nil {
		t.Fatal(err)
	}
	if err := db.RawExecute(ctx, `CREATE INDEX idx_test_owner ON indexed_rows(server_id, required_user_id) WHERE required_user_id != 0;`, false); err != nil {
		t.Fatal(err)
	}

	serverField := NewField[IndexedRow, int64]("server_id")
	userField := NewField[IndexedRow, int64]("required_user_id")
	builder := db.Select[IndexedRow]().Where(And(Equal(serverField, 1), NotValue(userField, int64(0))))
	table, err := db.getTableInfo(reflect.TypeFor[IndexedRow]())
	if err != nil {
		t.Fatal(err)
	}
	query, args := builder.buildSQL(table, nil)

	conn, err := db.pool.Take(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer db.pool.Put(conn)
	rows, err := conn.raw.QueryContext(ctx, "EXPLAIN QUERY PLAN "+query, args)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()

	dest := make([]driver.Value, 4)
	found := false
	for {
		if err := rows.Next(dest); err != nil {
			break
		}
		if detail, ok := dest[3].(string); ok && strings.Contains(detail, "idx_test_owner") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("partial index was not selected for query: %s", query)
	}
}
