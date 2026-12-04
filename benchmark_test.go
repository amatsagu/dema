package dema

import (
	"context"
	"database/sql/driver"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/mattn/go-sqlite3"
)

func setupBenchDBWithPath(b *testing.B, path string) (*DB, *connPool) {
	b.Helper()

	seedBytes, err := os.ReadFile("seed.sql")
	if err != nil {
		b.Fatalf("failed to read seed.sql: %v", err)
	}

	db, err := Open(path, 5)
	if err != nil {
		b.Fatalf("failed to open dema db: %v", err)
	}

	conn, err := db.pool.Take(context.Background())
	if err != nil {
		b.Fatalf("failed to take conn: %v", err)
	}
	defer db.pool.Put(conn)

	_, _ = conn.raw.Exec("BEGIN;", nil)
	queries := strings.Split(string(seedBytes), ";")
	for _, q := range queries {
		q = strings.TrimSpace(q)
		if q == "" || strings.HasPrefix(q, "--") {
			continue
		}
		if _, err := conn.raw.Exec(q+";", nil); err != nil {
			b.Fatalf("failed executing seed query: %v", err)
		}
	}
	_, _ = conn.raw.Exec("COMMIT;", nil)

	db.Table[User]("users", nil, nil, nil)
	db.Table[Product]("products", nil, nil, nil)
	db.Table[Order]("orders", nil, nil, nil)

	return db, db.pool
}

func setupBenchDB(b *testing.B) (*DB, *connPool) {
	b.Helper()
	return setupBenchDBWithPath(b, ":memory:")
}

func scanRawBenchUser(dest []driver.Value, u *User) {
	if dest[0] != nil {
		bio := dest[0].(string)
		u.Bio = &bio
	} else {
		u.Bio = nil
	}
	u.Name = dest[1].(string)
	u.Age = int(dest[2].(int64))
	u.Score = dest[3].(float64)
	u.ID = uint32(dest[4].(int64))
	u.Active = dest[5].(int64) != 0
}

func rawExecStmt(ctx context.Context, conn *pooledConn, sql string, cache bool, args []driver.NamedValue) error {
	var rows driver.Rows
	var err error
	if cache {
		var stmt *sqlite3.SQLiteStmt
		stmt, err = conn.getOrPrepare(ctx, sql)
		if err != nil {
			return err
		}
		rows, err = stmt.QueryContext(ctx, args)
	} else {
		rows, err = conn.raw.QueryContext(ctx, sql, args)
	}
	if err != nil {
		return err
	}
	return rows.Close()
}

// --- SelectByID Runners ---

func runSelectByID_Cached_Raw(b *testing.B, pool *connPool) {
	b.Helper()
	ctx := context.Background()
	const q = "SELECT bio, surname, age, score, id, active FROM users WHERE id = ? LIMIT 1;"
	dest := make([]driver.Value, 6)
	b.ReportAllocs()

	for b.Loop() {
		conn, err := pool.Take(ctx)
		if err != nil {
			b.Fatal(err)
		}

		stmt, err := conn.getOrPrepare(ctx, q)
		if err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		rows, err := stmt.QueryContext(ctx, []driver.NamedValue{{Ordinal: 1, Value: int64(1)}})
		if err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		var u User
		if err := rows.Next(dest); err == nil {
			scanRawBenchUser(dest, &u)
		} else if err != io.EOF {
			_ = rows.Close()
			pool.Put(conn)
			b.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		pool.Put(conn)
	}
}

func runSelectByID_Cached_Dema(b *testing.B, db *DB) {
	b.Helper()
	ctx := context.Background()
	b.ReportAllocs()

	for b.Loop() {
		res, err := db.Select[User]().
			Where(Equal(UserField.ID, 1)).
			Limit(1).
			Run(ctx, true)
		if err != nil {
			b.Fatal(err)
		}
		if len(res) == 0 {
			b.Fatal("no user returned")
		}
	}
}

func runSelectByID_Transient_Raw(b *testing.B, pool *connPool) {
	b.Helper()
	ctx := context.Background()
	const q = "SELECT bio, surname, age, score, id, active FROM users WHERE id = ? LIMIT 1;"
	dest := make([]driver.Value, 6)
	b.ReportAllocs()

	for b.Loop() {
		conn, err := pool.Take(ctx)
		if err != nil {
			b.Fatal(err)
		}

		rows, err := conn.raw.QueryContext(ctx, q, []driver.NamedValue{{Ordinal: 1, Value: int64(1)}})
		if err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		var u User
		if err := rows.Next(dest); err == nil {
			scanRawBenchUser(dest, &u)
		} else if err != io.EOF {
			_ = rows.Close()
			pool.Put(conn)
			b.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		pool.Put(conn)
	}
}

func runSelectByID_Transient_Dema(b *testing.B, db *DB) {
	b.Helper()
	ctx := context.Background()
	b.ReportAllocs()

	for b.Loop() {
		res, err := db.Select[User]().
			Where(Equal(UserField.ID, 1)).
			Limit(1).
			Run(ctx, false)
		if err != nil {
			b.Fatal(err)
		}
		if len(res) == 0 {
			b.Fatal("no user returned")
		}
	}
}

// --- SelectFilter Runners ---

func runSelectFilter_Cached_Raw(b *testing.B, pool *connPool) {
	b.Helper()
	ctx := context.Background()
	const q = "SELECT bio, surname, age, score, id, active FROM users WHERE age BETWEEN ? AND ? ORDER BY age ASC LIMIT 10;"
	dest := make([]driver.Value, 6)
	b.ReportAllocs()

	for b.Loop() {
		conn, err := pool.Take(ctx)
		if err != nil {
			b.Fatal(err)
		}

		stmt, err := conn.getOrPrepare(ctx, q)
		if err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		rows, err := stmt.QueryContext(ctx, []driver.NamedValue{{Ordinal: 1, Value: int64(25)}, {Ordinal: 2, Value: int64(35)}})
		if err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}

		results := make([]User, 0, 10)
		for {
			err := rows.Next(dest)
			if err == io.EOF {
				break
			}
			if err != nil {
				_ = rows.Close()
				pool.Put(conn)
				b.Fatal(err)
			}
			var u User
			scanRawBenchUser(dest, &u)
			results = append(results, u)
		}
		if err := rows.Close(); err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		pool.Put(conn)
	}
}

func runSelectFilter_Cached_Dema(b *testing.B, db *DB) {
	b.Helper()
	ctx := context.Background()
	b.ReportAllocs()

	for b.Loop() {
		res, err := db.Select[User]().
			Where(Range(UserField.Age, 25, 35)).
			OrderBy(UserField.Age, Asc).
			Limit(10).
			Run(ctx, true)
		if err != nil {
			b.Fatal(err)
		}
		if len(res) == 0 {
			b.Fatal("no rows")
		}
	}
}

func runSelectFilter_Transient_Raw(b *testing.B, pool *connPool) {
	b.Helper()
	ctx := context.Background()
	const q = "SELECT bio, surname, age, score, id, active FROM users WHERE age BETWEEN ? AND ? ORDER BY age ASC LIMIT 10;"
	dest := make([]driver.Value, 6)
	b.ReportAllocs()

	for b.Loop() {
		conn, err := pool.Take(ctx)
		if err != nil {
			b.Fatal(err)
		}

		rows, err := conn.raw.QueryContext(ctx, q, []driver.NamedValue{{Ordinal: 1, Value: int64(25)}, {Ordinal: 2, Value: int64(35)}})
		if err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}

		results := make([]User, 0, 10)
		for {
			err := rows.Next(dest)
			if err == io.EOF {
				break
			}
			if err != nil {
				_ = rows.Close()
				pool.Put(conn)
				b.Fatal(err)
			}
			var u User
			scanRawBenchUser(dest, &u)
			results = append(results, u)
		}
		if err := rows.Close(); err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		pool.Put(conn)
	}
}

func runSelectFilter_Transient_Dema(b *testing.B, db *DB) {
	b.Helper()
	ctx := context.Background()
	b.ReportAllocs()

	for b.Loop() {
		res, err := db.Select[User]().
			Where(Range(UserField.Age, 25, 35)).
			OrderBy(UserField.Age, Asc).
			Limit(10).
			Run(ctx, false)
		if err != nil {
			b.Fatal(err)
		}
		if len(res) == 0 {
			b.Fatal("no rows")
		}
	}
}

// --- Insert Runners ---

func runInsert_Cached_Raw(b *testing.B, pool *connPool) {
	b.Helper()
	ctx := context.Background()
	const q = "INSERT INTO users (bio, surname, age, score, active) VALUES (?, ?, ?, ?, ?);"
	b.ReportAllocs()

	var i int
	for b.Loop() {
		i++
		conn, err := pool.Take(ctx)
		if err != nil {
			b.Fatal(err)
		}

		args := []driver.NamedValue{
			{Ordinal: 1, Value: nil},
			{Ordinal: 2, Value: fmt.Sprintf("BenchRaw-%d", i)},
			{Ordinal: 3, Value: int64(30)},
			{Ordinal: 4, Value: 95.5},
			{Ordinal: 5, Value: true},
		}
		if err := rawExecStmt(ctx, conn, q, true, args); err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		pool.Put(conn)
	}
}

func runInsert_Cached_Dema(b *testing.B, db *DB) {
	b.Helper()
	ctx := context.Background()
	b.ReportAllocs()

	var i int
	for b.Loop() {
		i++
		u := User{
			Name:   fmt.Sprintf("BenchDema-%d", i),
			Age:    30,
			Active: true,
			Score:  95.5,
		}
		if err := db.Insert(ctx, u, true); err != nil {
			b.Fatal(err)
		}
	}
}

func runInsert_Transient_Raw(b *testing.B, pool *connPool) {
	b.Helper()
	ctx := context.Background()
	const q = "INSERT INTO users (bio, surname, age, score, active) VALUES (?, ?, ?, ?, ?);"
	b.ReportAllocs()

	var i int
	for b.Loop() {
		i++
		conn, err := pool.Take(ctx)
		if err != nil {
			b.Fatal(err)
		}

		args := []driver.NamedValue{
			{Ordinal: 1, Value: nil},
			{Ordinal: 2, Value: fmt.Sprintf("BenchRaw-%d", i)},
			{Ordinal: 3, Value: int64(30)},
			{Ordinal: 4, Value: 95.5},
			{Ordinal: 5, Value: true},
		}
		if err := rawExecStmt(ctx, conn, q, false, args); err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		pool.Put(conn)
	}
}

func runInsert_Transient_Dema(b *testing.B, db *DB) {
	b.Helper()
	ctx := context.Background()
	b.ReportAllocs()

	var i int
	for b.Loop() {
		i++
		u := User{
			Name:   fmt.Sprintf("BenchDema-%d", i),
			Age:    30,
			Active: true,
			Score:  95.5,
		}
		if err := db.Insert(ctx, u, false); err != nil {
			b.Fatal(err)
		}
	}
}

// --- Update Runners ---

func runUpdate_Cached_Raw(b *testing.B, pool *connPool) {
	b.Helper()
	ctx := context.Background()
	const q = "UPDATE users SET surname = ?, age = ? WHERE id = ?;"
	b.ReportAllocs()

	for b.Loop() {
		conn, err := pool.Take(ctx)
		if err != nil {
			b.Fatal(err)
		}

		args := []driver.NamedValue{
			{Ordinal: 1, Value: "UpdatedRaw"},
			{Ordinal: 2, Value: int64(33)},
			{Ordinal: 3, Value: int64(1)},
		}
		if err := rawExecStmt(ctx, conn, q, true, args); err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		pool.Put(conn)
	}
}

func runUpdate_Cached_Dema(b *testing.B, db *DB) {
	b.Helper()
	ctx := context.Background()
	b.ReportAllocs()

	for b.Loop() {
		err := db.Update[User]().
			Set(UserField.Name, "UpdatedDema").
			Set(UserField.Age, 33).
			Where(Equal(UserField.ID, 1)).
			Run(ctx, true)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func runUpdate_Transient_Raw(b *testing.B, pool *connPool) {
	b.Helper()
	ctx := context.Background()
	const q = "UPDATE users SET surname = ?, age = ? WHERE id = ?;"
	b.ReportAllocs()

	for b.Loop() {
		conn, err := pool.Take(ctx)
		if err != nil {
			b.Fatal(err)
		}

		args := []driver.NamedValue{
			{Ordinal: 1, Value: "UpdatedRaw"},
			{Ordinal: 2, Value: int64(33)},
			{Ordinal: 3, Value: int64(1)},
		}
		if err := rawExecStmt(ctx, conn, q, false, args); err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		pool.Put(conn)
	}
}

func runUpdate_Transient_Dema(b *testing.B, db *DB) {
	b.Helper()
	ctx := context.Background()
	b.ReportAllocs()

	for b.Loop() {
		err := db.Update[User]().
			Set(UserField.Name, "UpdatedDema").
			Set(UserField.Age, 33).
			Where(Equal(UserField.ID, 1)).
			Run(ctx, false)
		if err != nil {
			b.Fatal(err)
		}
	}
}

// --- Upsert Runners ---

func runUpsert_Cached_Raw(b *testing.B, pool *connPool) {
	b.Helper()
	ctx := context.Background()
	const q = `INSERT INTO products (sku, name, price, stock, category) VALUES (?, ?, ?, ?, ?)
				ON CONFLICT(sku) DO UPDATE SET name = excluded.name, price = excluded.price, stock = excluded.stock, category = excluded.category;`
	b.ReportAllocs()

	for b.Loop() {
		conn, err := pool.Take(ctx)
		if err != nil {
			b.Fatal(err)
		}

		args := []driver.NamedValue{
			{Ordinal: 1, Value: "SKU-0001"},
			{Ordinal: 2, Value: "Raw Product"},
			{Ordinal: 3, Value: int64(100)},
			{Ordinal: 4, Value: int64(50)},
			{Ordinal: 5, Value: "Electronics"},
		}
		if err := rawExecStmt(ctx, conn, q, true, args); err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		pool.Put(conn)
	}
}

func runUpsert_Cached_Dema(b *testing.B, db *DB) {
	b.Helper()
	ctx := context.Background()
	p := Product{
		SKU:      "SKU-0001",
		Name:     "Dema Product",
		Price:    100,
		Stock:    50,
		Category: "Electronics",
	}
	b.ReportAllocs()

	for b.Loop() {
		if err := db.Upsert(ctx, p, true); err != nil {
			b.Fatal(err)
		}
	}
}

func runUpsert_Transient_Raw(b *testing.B, pool *connPool) {
	b.Helper()
	ctx := context.Background()
	const q = `INSERT INTO products (sku, name, price, stock, category) VALUES (?, ?, ?, ?, ?)
				ON CONFLICT(sku) DO UPDATE SET name = excluded.name, price = excluded.price, stock = excluded.stock, category = excluded.category;`
	b.ReportAllocs()

	for b.Loop() {
		conn, err := pool.Take(ctx)
		if err != nil {
			b.Fatal(err)
		}

		args := []driver.NamedValue{
			{Ordinal: 1, Value: "SKU-0001"},
			{Ordinal: 2, Value: "Raw Product"},
			{Ordinal: 3, Value: int64(100)},
			{Ordinal: 4, Value: int64(50)},
			{Ordinal: 5, Value: "Electronics"},
		}
		if err := rawExecStmt(ctx, conn, q, false, args); err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		pool.Put(conn)
	}
}

func runUpsert_Transient_Dema(b *testing.B, db *DB) {
	b.Helper()
	ctx := context.Background()
	p := Product{
		SKU:      "SKU-0001",
		Name:     "Dema Product",
		Price:    100,
		Stock:    50,
		Category: "Electronics",
	}
	b.ReportAllocs()

	for b.Loop() {
		if err := db.Upsert(ctx, p, false); err != nil {
			b.Fatal(err)
		}
	}
}

// --- Benchmark Definitions (In-Memory) ---

func BenchmarkSelectByID_Cached_Raw(b *testing.B) {
	db, pool := setupBenchDB(b)
	defer db.Close()
	runSelectByID_Cached_Raw(b, pool)
}

func BenchmarkSelectByID_Cached_Dema(b *testing.B) {
	db, _ := setupBenchDB(b)
	defer db.Close()
	runSelectByID_Cached_Dema(b, db)
}

func BenchmarkSelectByID_Transient_Raw(b *testing.B) {
	db, pool := setupBenchDB(b)
	defer db.Close()
	runSelectByID_Transient_Raw(b, pool)
}

func BenchmarkSelectByID_Transient_Dema(b *testing.B) {
	db, _ := setupBenchDB(b)
	defer db.Close()
	runSelectByID_Transient_Dema(b, db)
}

func BenchmarkSelectFilter_Cached_Raw(b *testing.B) {
	db, pool := setupBenchDB(b)
	defer db.Close()
	runSelectFilter_Cached_Raw(b, pool)
}

func BenchmarkSelectFilter_Cached_Dema(b *testing.B) {
	db, _ := setupBenchDB(b)
	defer db.Close()
	runSelectFilter_Cached_Dema(b, db)
}

func BenchmarkSelectFilter_Transient_Raw(b *testing.B) {
	db, pool := setupBenchDB(b)
	defer db.Close()
	runSelectFilter_Transient_Raw(b, pool)
}

func BenchmarkSelectFilter_Transient_Dema(b *testing.B) {
	db, _ := setupBenchDB(b)
	defer db.Close()
	runSelectFilter_Transient_Dema(b, db)
}

func BenchmarkInsert_Cached_Raw(b *testing.B) {
	db, pool := setupBenchDB(b)
	defer db.Close()
	runInsert_Cached_Raw(b, pool)
}

func BenchmarkInsert_Cached_Dema(b *testing.B) {
	db, _ := setupBenchDB(b)
	defer db.Close()
	runInsert_Cached_Dema(b, db)
}

func BenchmarkInsert_Transient_Raw(b *testing.B) {
	db, pool := setupBenchDB(b)
	defer db.Close()
	runInsert_Transient_Raw(b, pool)
}

func BenchmarkInsert_Transient_Dema(b *testing.B) {
	db, _ := setupBenchDB(b)
	defer db.Close()
	runInsert_Transient_Dema(b, db)
}

func BenchmarkUpdate_Cached_Raw(b *testing.B) {
	db, pool := setupBenchDB(b)
	defer db.Close()
	runUpdate_Cached_Raw(b, pool)
}

func BenchmarkUpdate_Cached_Dema(b *testing.B) {
	db, _ := setupBenchDB(b)
	defer db.Close()
	runUpdate_Cached_Dema(b, db)
}

func BenchmarkUpdate_Transient_Raw(b *testing.B) {
	db, pool := setupBenchDB(b)
	defer db.Close()
	runUpdate_Transient_Raw(b, pool)
}

func BenchmarkUpdate_Transient_Dema(b *testing.B) {
	db, _ := setupBenchDB(b)
	defer db.Close()
	runUpdate_Transient_Dema(b, db)
}

func BenchmarkUpsert_Cached_Raw(b *testing.B) {
	db, pool := setupBenchDB(b)
	defer db.Close()
	runUpsert_Cached_Raw(b, pool)
}

func BenchmarkUpsert_Cached_Dema(b *testing.B) {
	db, _ := setupBenchDB(b)
	defer db.Close()
	runUpsert_Cached_Dema(b, db)
}

func BenchmarkUpsert_Transient_Raw(b *testing.B) {
	db, pool := setupBenchDB(b)
	defer db.Close()
	runUpsert_Transient_Raw(b, pool)
}

func BenchmarkUpsert_Transient_Dema(b *testing.B) {
	db, _ := setupBenchDB(b)
	defer db.Close()
	runUpsert_Transient_Dema(b, db)
}

// --- Count Runners ---

func runCount_Cached_Raw(b *testing.B, pool *connPool) {
	b.Helper()
	ctx := context.Background()
	const q = `SELECT COUNT(*) FROM "users";`
	dest := make([]driver.Value, 1)
	b.ReportAllocs()

	for b.Loop() {
		conn, err := pool.Take(ctx)
		if err != nil {
			b.Fatal(err)
		}

		stmt, err := conn.getOrPrepare(ctx, q)
		if err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		rows, err := stmt.QueryContext(ctx, nil)
		if err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		var count int64
		if err := rows.Next(dest); err == nil {
			count = dest[0].(int64)
		} else if err != io.EOF {
			_ = rows.Close()
			pool.Put(conn)
			b.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		pool.Put(conn)
		if count == 0 {
			b.Fatal("unexpected 0 count")
		}
	}
}

func runCount_Cached_Dema(b *testing.B, db *DB) {
	b.Helper()
	ctx := context.Background()
	b.ReportAllocs()

	for b.Loop() {
		count, err := db.Count[User](nil).Run(ctx, true)
		if err != nil {
			b.Fatal(err)
		}
		if count == 0 {
			b.Fatal("unexpected 0 count")
		}
	}
}

func runCount_Transient_Raw(b *testing.B, pool *connPool) {
	b.Helper()
	ctx := context.Background()
	const q = `SELECT COUNT(*) FROM "users";`
	dest := make([]driver.Value, 1)
	b.ReportAllocs()

	for b.Loop() {
		conn, err := pool.Take(ctx)
		if err != nil {
			b.Fatal(err)
		}

		rows, err := conn.raw.QueryContext(ctx, q, nil)
		if err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		var count int64
		if err := rows.Next(dest); err == nil {
			count = dest[0].(int64)
		} else if err != io.EOF {
			_ = rows.Close()
			pool.Put(conn)
			b.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		pool.Put(conn)
		if count == 0 {
			b.Fatal("unexpected 0 count")
		}
	}
}

func runCount_Transient_Dema(b *testing.B, db *DB) {
	b.Helper()
	ctx := context.Background()
	b.ReportAllocs()

	for b.Loop() {
		count, err := db.Count[User](nil).Run(ctx, false)
		if err != nil {
			b.Fatal(err)
		}
		if count == 0 {
			b.Fatal("unexpected 0 count")
		}
	}
}

func BenchmarkCount_Cached_Raw(b *testing.B) {
	db, pool := setupBenchDB(b)
	defer db.Close()
	runCount_Cached_Raw(b, pool)
}

func BenchmarkCount_Cached_Dema(b *testing.B) {
	db, _ := setupBenchDB(b)
	defer db.Close()
	runCount_Cached_Dema(b, db)
}

func BenchmarkCount_Transient_Raw(b *testing.B) {
	db, pool := setupBenchDB(b)
	defer db.Close()
	runCount_Transient_Raw(b, pool)
}

func BenchmarkCount_Transient_Dema(b *testing.B) {
	db, _ := setupBenchDB(b)
	defer db.Close()
	runCount_Transient_Dema(b, db)
}

// --- Delete Runners ---

func runDelete_Cached_Raw(b *testing.B, pool *connPool) {
	b.Helper()
	ctx := context.Background()
	const q = `DELETE FROM "users" WHERE id = ?;`
	b.ReportAllocs()

	for b.Loop() {
		conn, err := pool.Take(ctx)
		if err != nil {
			b.Fatal(err)
		}

		args := []driver.NamedValue{{Ordinal: 1, Value: int64(999999)}}
		if err := rawExecStmt(ctx, conn, q, true, args); err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		pool.Put(conn)
	}
}

func runDelete_Cached_Dema(b *testing.B, db *DB) {
	b.Helper()
	ctx := context.Background()
	b.ReportAllocs()

	for b.Loop() {
		err := db.Delete[User]().
			Where(Equal(UserField.ID, 999999)).
			Run(ctx, true)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func runDelete_Transient_Raw(b *testing.B, pool *connPool) {
	b.Helper()
	ctx := context.Background()
	const q = `DELETE FROM "users" WHERE id = ?;`
	b.ReportAllocs()

	for b.Loop() {
		conn, err := pool.Take(ctx)
		if err != nil {
			b.Fatal(err)
		}

		args := []driver.NamedValue{{Ordinal: 1, Value: int64(999999)}}
		if err := rawExecStmt(ctx, conn, q, false, args); err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		pool.Put(conn)
	}
}

func runDelete_Transient_Dema(b *testing.B, db *DB) {
	b.Helper()
	ctx := context.Background()
	b.ReportAllocs()

	for b.Loop() {
		err := db.Delete[User]().
			Where(Equal(UserField.ID, 999999)).
			Run(ctx, false)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDelete_Cached_Raw(b *testing.B) {
	db, pool := setupBenchDB(b)
	defer db.Close()
	runDelete_Cached_Raw(b, pool)
}

func BenchmarkDelete_Cached_Dema(b *testing.B) {
	db, _ := setupBenchDB(b)
	defer db.Close()
	runDelete_Cached_Dema(b, db)
}

func BenchmarkDelete_Transient_Raw(b *testing.B) {
	db, pool := setupBenchDB(b)
	defer db.Close()
	runDelete_Transient_Raw(b, pool)
}

func BenchmarkDelete_Transient_Dema(b *testing.B) {
	db, _ := setupBenchDB(b)
	defer db.Close()
	runDelete_Transient_Dema(b, db)
}

// --- Returning Runners ---

func runInsert_Returning_Raw(b *testing.B, pool *connPool) {
	b.Helper()
	ctx := context.Background()
	const q = `INSERT INTO users (bio, surname, age, score, active) VALUES (?, ?, ?, ?, ?) RETURNING bio, surname, age, score, id, active;`
	dest := make([]driver.Value, 6)
	b.ReportAllocs()

	var i int
	for b.Loop() {
		i++
		conn, err := pool.Take(ctx)
		if err != nil {
			b.Fatal(err)
		}

		stmt, err := conn.getOrPrepare(ctx, q)
		if err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		args := []driver.NamedValue{
			{Ordinal: 1, Value: nil},
			{Ordinal: 2, Value: fmt.Sprintf("BenchRaw-%d", i)},
			{Ordinal: 3, Value: int64(30)},
			{Ordinal: 4, Value: 95.5},
			{Ordinal: 5, Value: true},
		}
		rows, err := stmt.QueryContext(ctx, args)
		if err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		var u User
		if err := rows.Next(dest); err == nil {
			scanRawBenchUser(dest, &u)
		} else if err != io.EOF {
			_ = rows.Close()
			pool.Put(conn)
			b.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		pool.Put(conn)
	}
}

func runInsert_Returning_Dema(b *testing.B, db *DB) {
	b.Helper()
	ctx := context.Background()
	b.ReportAllocs()

	var i int
	for b.Loop() {
		i++
		u := User{
			Name:   fmt.Sprintf("BenchDema-%d", i),
			Age:    30,
			Active: true,
			Score:  95.5,
		}
		res, err := db.InsertInto(u).Returning().Run(ctx, true)
		if err != nil || len(res) == 0 {
			b.Fatalf("Insert Returning failed: %v", err)
		}
	}
}

func runInsert_Then_Select_Raw(b *testing.B, pool *connPool) {
	b.Helper()
	ctx := context.Background()
	const insQ = "INSERT INTO users (bio, surname, age, score, active) VALUES (?, ?, ?, ?, ?);"
	const selQ = "SELECT bio, surname, age, score, id, active FROM users WHERE surname = ? LIMIT 1;"
	dest := make([]driver.Value, 6)
	b.ReportAllocs()

	var i int
	for b.Loop() {
		i++
		name := fmt.Sprintf("BenchRaw-%d", i)
		conn, err := pool.Take(ctx)
		if err != nil {
			b.Fatal(err)
		}

		insertArgs := []driver.NamedValue{
			{Ordinal: 1, Value: nil},
			{Ordinal: 2, Value: name},
			{Ordinal: 3, Value: int64(30)},
			{Ordinal: 4, Value: 95.5},
			{Ordinal: 5, Value: true},
		}
		if err := rawExecStmt(ctx, conn, insQ, true, insertArgs); err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		pool.Put(conn)

		conn, err = pool.Take(ctx)
		if err != nil {
			b.Fatal(err)
		}
		stmt, err := conn.getOrPrepare(ctx, selQ)
		if err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		rows, err := stmt.QueryContext(ctx, []driver.NamedValue{{Ordinal: 1, Value: name}})
		if err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		var u User
		if err := rows.Next(dest); err == nil {
			scanRawBenchUser(dest, &u)
		} else if err != io.EOF {
			_ = rows.Close()
			pool.Put(conn)
			b.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		pool.Put(conn)
	}
}

func runInsert_Then_Select_Dema(b *testing.B, db *DB) {
	b.Helper()
	ctx := context.Background()
	b.ReportAllocs()

	var i int
	for b.Loop() {
		i++
		name := fmt.Sprintf("BenchDema-%d", i)
		u := User{
			Name:   name,
			Age:    30,
			Active: true,
			Score:  95.5,
		}
		if err := db.Insert(ctx, u, true); err != nil {
			b.Fatal(err)
		}
		res, err := db.Select[User]().
			Where(Equal(UserField.Name, name)).
			Limit(1).
			Run(ctx, true)
		if err != nil || len(res) == 0 {
			b.Fatalf("Select after insert failed: %v", err)
		}
	}
}

func runUpdate_Returning_Raw(b *testing.B, pool *connPool) {
	b.Helper()
	ctx := context.Background()
	const q = `UPDATE users SET surname = ?, age = ? WHERE id = ? RETURNING bio, surname, age, score, id, active;`
	dest := make([]driver.Value, 6)
	b.ReportAllocs()

	for b.Loop() {
		conn, err := pool.Take(ctx)
		if err != nil {
			b.Fatal(err)
		}

		stmt, err := conn.getOrPrepare(ctx, q)
		if err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		args := []driver.NamedValue{
			{Ordinal: 1, Value: "UpdatedRaw"},
			{Ordinal: 2, Value: int64(33)},
			{Ordinal: 3, Value: int64(1)},
		}
		rows, err := stmt.QueryContext(ctx, args)
		if err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		var u User
		if err := rows.Next(dest); err == nil {
			scanRawBenchUser(dest, &u)
		} else if err != io.EOF {
			_ = rows.Close()
			pool.Put(conn)
			b.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		pool.Put(conn)
	}
}

func runUpdate_Returning_Dema(b *testing.B, db *DB) {
	b.Helper()
	ctx := context.Background()
	b.ReportAllocs()

	for b.Loop() {
		res, err := db.Update[User]().
			Set(UserField.Name, "UpdatedDema").
			Set(UserField.Age, 33).
			Where(Equal(UserField.ID, 1)).
			Returning().
			Run(ctx, true)
		if err != nil || len(res) == 0 {
			b.Fatalf("Update Returning failed: %v", err)
		}
	}
}

func runDelete_Returning_Raw(b *testing.B, pool *connPool) {
	b.Helper()
	ctx := context.Background()
	const q = `DELETE FROM "users" WHERE id = ? RETURNING id;`
	dest := make([]driver.Value, 1)
	b.ReportAllocs()

	for b.Loop() {
		conn, err := pool.Take(ctx)
		if err != nil {
			b.Fatal(err)
		}

		stmt, err := conn.getOrPrepare(ctx, q)
		if err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		rows, err := stmt.QueryContext(ctx, []driver.NamedValue{{Ordinal: 1, Value: int64(999999)}})
		if err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		var u User
		if err := rows.Next(dest); err == nil {
			u.ID = uint32(dest[0].(int64))
		} else if err != io.EOF {
			_ = rows.Close()
			pool.Put(conn)
			b.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			pool.Put(conn)
			b.Fatal(err)
		}
		pool.Put(conn)
	}
}

func runDelete_Returning_Dema(b *testing.B, db *DB) {
	b.Helper()
	ctx := context.Background()
	b.ReportAllocs()

	for b.Loop() {
		_, err := db.Delete[User]().
			Where(Equal(UserField.ID, 999999)).
			Returning(UserField.ID).
			Run(ctx, true)
		if err != nil {
			b.Fatalf("Delete Returning failed: %v", err)
		}
	}
}

func BenchmarkInsert_Returning_Raw(b *testing.B) {
	db, pool := setupBenchDB(b)
	defer db.Close()
	runInsert_Returning_Raw(b, pool)
}

func BenchmarkInsert_Returning_Dema(b *testing.B) {
	db, _ := setupBenchDB(b)
	defer db.Close()
	runInsert_Returning_Dema(b, db)
}

func BenchmarkInsert_Then_Select_Raw(b *testing.B) {
	db, pool := setupBenchDB(b)
	defer db.Close()
	runInsert_Then_Select_Raw(b, pool)
}

func BenchmarkInsert_Then_Select_Dema(b *testing.B) {
	db, _ := setupBenchDB(b)
	defer db.Close()
	runInsert_Then_Select_Dema(b, db)
}

func BenchmarkUpdate_Returning_Raw(b *testing.B) {
	db, pool := setupBenchDB(b)
	defer db.Close()
	runUpdate_Returning_Raw(b, pool)
}

func BenchmarkUpdate_Returning_Dema(b *testing.B) {
	db, _ := setupBenchDB(b)
	defer db.Close()
	runUpdate_Returning_Dema(b, db)
}

func BenchmarkDelete_Returning_Raw(b *testing.B) {
	db, pool := setupBenchDB(b)
	defer db.Close()
	runDelete_Returning_Raw(b, pool)
}

func BenchmarkDelete_Returning_Dema(b *testing.B) {
	db, _ := setupBenchDB(b)
	defer db.Close()
	runDelete_Returning_Dema(b, db)
}

// --- Backward-Compatible Aliases ---

func BenchmarkSelectByID_Raw(b *testing.B)    { BenchmarkSelectByID_Cached_Raw(b) }
func BenchmarkSelectByID_Dema(b *testing.B)   { BenchmarkSelectByID_Cached_Dema(b) }
func BenchmarkSelectFilter_Raw(b *testing.B)  { BenchmarkSelectFilter_Cached_Raw(b) }
func BenchmarkSelectFilter_Dema(b *testing.B) { BenchmarkSelectFilter_Cached_Dema(b) }
func BenchmarkInsert_Raw(b *testing.B)        { BenchmarkInsert_Cached_Raw(b) }
func BenchmarkInsert_Dema(b *testing.B)       { BenchmarkInsert_Cached_Dema(b) }
func BenchmarkUpdate_Raw(b *testing.B)        { BenchmarkUpdate_Cached_Raw(b) }
func BenchmarkUpdate_Dema(b *testing.B)       { BenchmarkUpdate_Cached_Dema(b) }
func BenchmarkUpsert_Raw(b *testing.B)        { BenchmarkUpsert_Cached_Raw(b) }
func BenchmarkUpsert_Dema(b *testing.B)       { BenchmarkUpsert_Cached_Dema(b) }
func BenchmarkCount_Raw(b *testing.B)         { BenchmarkCount_Cached_Raw(b) }
func BenchmarkCount_Dema(b *testing.B)        { BenchmarkCount_Cached_Dema(b) }
func BenchmarkDelete_Raw(b *testing.B)        { BenchmarkDelete_Cached_Raw(b) }
func BenchmarkDelete_Dema(b *testing.B)       { BenchmarkDelete_Cached_Dema(b) }

func BenchmarkInsertBatch_Dema(b *testing.B) {
	db, _ := setupBenchDB(b)
	defer func() { _ = db.Close() }()
	ctx := context.Background()

	const rowCount = 250
	rows := make([]User, rowCount)
	for i := range rows {
		rows[i] = User{Name: "Batch", Age: 20 + i, Active: true, Score: float64(i)}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		tx, err := db.Transaction(ctx)
		if err != nil {
			b.Fatal(err)
		}
		if err := tx.InsertInto(rows...).RunBatch(true); err != nil {
			_ = tx.Rollback()
			b.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkInsertBatch_PerRow_Dema(b *testing.B) {
	db, _ := setupBenchDB(b)
	defer func() { _ = db.Close() }()
	ctx := context.Background()

	const rowCount = 250
	rows := make([]User, rowCount)
	for i := range rows {
		rows[i] = User{Name: "PerRow", Age: 20 + i, Active: true, Score: float64(i)}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		tx, err := db.Transaction(ctx)
		if err != nil {
			b.Fatal(err)
		}
		if err := tx.InsertInto(rows...).Run(true); err != nil {
			_ = tx.Rollback()
			b.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			b.Fatal(err)
		}
	}
}
