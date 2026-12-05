package dema

import (
	"context"
	"testing"
)

func TestImmediateTransaction(t *testing.T) {
	db := setupTestDB(t)
	defer func() { _ = db.Close() }()
	ctx := context.Background()

	tx, err := db.ImmediateTransaction(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Insert(User{ID: 9001, Name: "Immediate", Age: 30}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	users, err := db.Select[User]().Where(Equal(UserField.ID, 9001)).Run(ctx, true)
	if err != nil || len(users) != 1 {
		t.Fatalf("committed row = %v, err=%v", users, err)
	}

	tx, err = db.ImmediateTransaction(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Insert(User{ID: 9002, Name: "Rollback", Age: 31}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}

	users, err = db.Select[User]().Where(Equal(UserField.ID, 9002)).Run(ctx, true)
	if err != nil || len(users) != 0 {
		t.Fatalf("rolled-back row = %v, err=%v", users, err)
	}
}
