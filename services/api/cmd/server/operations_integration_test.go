package main

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func openOperationsTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := testDatabaseURL(t)
	if err := runMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	return db
}

func TestTransactionRetentionIsBoundedAndResumesAfterRestart(t *testing.T) {
	db := openOperationsTestDB(t)
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	userID := uuid.NewString()
	if err := tx.Exec("INSERT INTO users (id,email,password_hash) VALUES (?,?,?)", userID, userID+"@example.test", "synthetic").Error; err != nil {
		t.Fatal(err)
	}
	deleted, purge := time.Now().UTC().Add(-31*24*time.Hour), time.Now().UTC().Add(-time.Hour)
	for i := 0; i < transactionPurgeBatchSize+1; i++ {
		id := uuid.NewString()
		if err := tx.Exec("INSERT INTO transactions (id,user_id,kind,amount,transaction_date,deleted_at,purge_at) VALUES (?,?,?,?,?,?,?)", id, userID, "expense", 10, "2026-01-01", deleted, purge).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := purgeExpiredTransactions(tx, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	var remaining int64
	if err := tx.Table("transactions").Where("user_id = ?", userID).Count(&remaining).Error; err != nil {
		t.Fatal(err)
	}
	if remaining != 1 {
		t.Fatalf("one bounded page should leave one row, got %d", remaining)
	}
	// A later startup/hourly pass resumes and an additional pass is harmless.
	if err := purgeExpiredTransactions(tx, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := purgeExpiredTransactions(tx, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Table("transactions").Where("user_id = ?", userID).Count(&remaining).Error; err != nil || remaining != 0 {
		t.Fatalf("cleanup did not resume safely: remaining=%d err=%v", remaining, err)
	}
}

func TestAccountRetentionDeletesBoundedCascadesAndResumes(t *testing.T) {
	db := openOperationsTestDB(t)
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	deleted := time.Now().UTC().Add(-31 * 24 * time.Hour)
	for i := 0; i < accountPurgeBatchSize+1; i++ {
		id := uuid.NewString()
		if err := tx.Exec("INSERT INTO users (id,email,password_hash,deleted_at) VALUES (?,?,?,?)", id, fmt.Sprintf("purge-%s@example.test", id), "synthetic", deleted).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := purgeDeletedAccounts(tx); err != nil {
		t.Fatal(err)
	}
	var remaining int64
	if err := tx.Table("users").Where("deleted_at IS NOT NULL").Count(&remaining).Error; err != nil || remaining != 1 {
		t.Fatalf("account cleanup was not bounded: remaining=%d err=%v", remaining, err)
	}
	if err := purgeDeletedAccounts(tx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Table("users").Where("deleted_at IS NOT NULL").Count(&remaining).Error; err != nil || remaining != 0 {
		t.Fatalf("account cleanup did not resume: remaining=%d err=%v", remaining, err)
	}
}

func TestRecurringCatchUpIsBoundedAndRecoversAfterInterruptedTransaction(t *testing.T) {
	db := openOperationsTestDB(t)
	seed := db.Begin()
	if seed.Error != nil {
		t.Fatal(seed.Error)
	}
	userID, scheduleID := uuid.NewString(), uuid.NewString()
	if err := seed.Exec("INSERT INTO users (id,email,password_hash) VALUES (?,?,?)", userID, userID+"@example.test", "synthetic").Error; err != nil {
		seed.Rollback()
		t.Fatal(err)
	}
	start := time.Date(2010, 1, 1, 0, 0, 0, 0, time.UTC)
	through := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	if err := seed.Exec("INSERT INTO recurring_transactions (id,user_id,kind,amount,frequency,next_occurrence,anchor_date) VALUES (?,?,?,?,?,?,?)", scheduleID, userID, "expense", 100, "weekly", start, start).Error; err != nil {
		seed.Rollback()
		t.Fatal(err)
	}
	if err := seed.Commit().Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Exec("DELETE FROM users WHERE id = ?", userID).Error })

	interrupted := db.Begin()
	if err := materializeRecurring(interrupted, userID, through); err != nil {
		t.Fatal(err)
	}
	if err := interrupted.Rollback().Error; err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Table("recurring_occurrences").Where("recurring_transaction_id = ?", scheduleID).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("rolled-back catch-up left partial occurrences: count=%d err=%v", count, err)
	}

	runCatchUp := func() {
		run := db.Begin()
		if run.Error != nil {
			t.Fatal(run.Error)
		}
		if err := materializeRecurring(run, userID, through); err != nil {
			run.Rollback()
			t.Fatal(err)
		}
		if err := run.Commit().Error; err != nil {
			t.Fatal(err)
		}
	}
	for pass := 1; pass <= 2; pass++ {
		runCatchUp()
		if err := db.Table("recurring_occurrences").Where("recurring_transaction_id = ?", scheduleID).Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if want := int64(pass * maxRecurringOccurrencesPerSync); count != want {
			t.Fatalf("catch-up pass %d inserted %d total occurrences, want %d", pass, count, want)
		}
	}
	runCatchUp()
	if err := db.Table("recurring_occurrences").Where("recurring_transaction_id = ?", scheduleID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count <= 2*maxRecurringOccurrencesPerSync {
		t.Fatal("the next bounded pass did not resume catch-up")
	}
	runCatchUp()
	if err := db.Table("recurring_occurrences").Where("recurring_transaction_id = ?", scheduleID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	var afterRetry int64
	if err := db.Table("recurring_occurrences").Where("recurring_transaction_id = ?", scheduleID).Count(&afterRetry).Error; err != nil || afterRetry != count {
		t.Fatalf("completed catch-up retry duplicated data: before=%d after=%d err=%v", count, afterRetry, err)
	}
}
