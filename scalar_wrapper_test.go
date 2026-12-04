package dema

import (
	"context"
	"path/filepath"
	"testing"
)

type TestSnowflake uint64
type testUserID struct{ TestSnowflake }
type testRoleID struct{ TestSnowflake }

type scalarWrapperModel struct {
	ID       testUserID  `db:"id,pk"`
	Optional *testRoleID `db:"optional"`
	Name     string      `db:"name"`
}

var scalarWrapperField = struct {
	ID       Field[scalarWrapperModel, testUserID]
	Optional Field[scalarWrapperModel, *testRoleID]
}{
	ID:       NewField[scalarWrapperModel, testUserID]("id"),
	Optional: NewField[scalarWrapperModel, *testRoleID]("optional"),
}

func TestScalarWrapper(t *testing.T) {
	ctx := context.Background()
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	db.Table[scalarWrapperModel]("scalar_wrapper_models", nil, nil, nil)
	if err := db.RawExecute(ctx, "CREATE TABLE scalar_wrapper_models (id INTEGER PRIMARY KEY, optional INTEGER, name TEXT NOT NULL)", false); err != nil {
		t.Fatal(err)
	}

	roleID := testRoleID{TestSnowflake: 99}
	if err := db.Insert(ctx, []scalarWrapperModel{
		{ID: testUserID{TestSnowflake: 1}, Name: "first"},
		{ID: testUserID{TestSnowflake: 2}, Optional: &roleID, Name: "second"},
	}); err != nil {
		t.Fatal(err)
	}

	rows, err := db.Select[scalarWrapperModel]().Where(Equal(scalarWrapperField.ID, testUserID{TestSnowflake: 2})).Limit(1).Run(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Optional == nil || rows[0].Optional.TestSnowflake != roleID.TestSnowflake {
		t.Fatalf("unexpected rows: %+v", rows)
	}

	all, err := db.Select[scalarWrapperModel]().Run(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].ID.TestSnowflake != 1 || all[1].ID.TestSnowflake != 2 {
		t.Fatalf("unexpected ids: %+v", all)
	}
	if all[0].Optional != nil {
		t.Fatalf("first optional = %+v, want nil", all[0].Optional)
	}
	byRole, err := db.Select[scalarWrapperModel]().Where(Equal(scalarWrapperField.Optional, &roleID)).Limit(1).Run(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(byRole) != 1 || byRole[0].ID.TestSnowflake != 2 {
		t.Fatalf("unexpected pointer matches: %+v", byRole)
	}
	ids, err := db.RawQuery[testUserID](ctx, "SELECT id FROM scalar_wrapper_models ORDER BY id", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0].TestSnowflake != 1 || ids[1].TestSnowflake != 2 {
		t.Fatalf("unexpected raw ids: %+v", ids)
	}

	if err := db.Delete[scalarWrapperModel]().Where(Equal(scalarWrapperField.ID, testUserID{TestSnowflake: 1})).Run(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := db.Upsert(ctx, scalarWrapperModel{ID: testUserID{TestSnowflake: 3}, Name: "third"}); err != nil {
		t.Fatal(err)
	}
	count, err := db.Count[scalarWrapperModel]().Run(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("count = %d, want 2", count)
	}
}

func BenchmarkScalarWrapperCondition(b *testing.B) {
	id := testUserID{TestSnowflake: 123456789}
	b.ReportAllocs()
	for b.Loop() {
		_ = encodeDriverValue(id)
	}
}

func BenchmarkScalarWrapperConditionPointer(b *testing.B) {
	id := testRoleID{TestSnowflake: 123456789}
	b.ReportAllocs()
	for b.Loop() {
		_ = encodeDriverValue(&id)
	}
}

func BenchmarkPlainScalarCondition(b *testing.B) {
	id := uint64(123456789)
	b.ReportAllocs()
	for b.Loop() {
		_ = encodeDriverValue(id)
	}
}

func BenchmarkScalarWrapperConditionSmall(b *testing.B) {
	id := testUserID{TestSnowflake: 42}
	b.ReportAllocs()
	for b.Loop() {
		_ = encodeDriverValue(id)
	}
}
