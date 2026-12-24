package main

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"
)

const testDatabaseName = "pocket_buddy_test"

func testDatabaseURL(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to a disposable local PostgreSQL database named pocket_buddy_test")
	}
	if err := validateTestDatabaseURL(dsn); err != nil {
		t.Fatal(err)
	}
	return dsn
}

func validateTestDatabaseURL(dsn string) error {
	parsed, err := url.Parse(dsn)
	if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") {
		return fmt.Errorf("TEST_DATABASE_URL must be a PostgreSQL URL")
	}
	host := parsed.Hostname()
	address := net.ParseIP(host)
	if host != "localhost" && (address == nil || !address.IsLoopback()) {
		return fmt.Errorf("TEST_DATABASE_URL must use localhost or a loopback IP; remote databases are refused")
	}
	if strings.TrimPrefix(parsed.Path, "/") != testDatabaseName {
		return fmt.Errorf("TEST_DATABASE_URL must target the dedicated %s database", testDatabaseName)
	}
	return nil
}

func TestValidateTestDatabaseURLRefusesRemoteAndNonTestDatabases(t *testing.T) {
	valid := "postgres://tester:synthetic@127.0.0.1:5432/pocket_buddy_test?sslmode=disable"
	if err := validateTestDatabaseURL(valid); err != nil {
		t.Fatalf("local test database rejected: %v", err)
	}
	for _, dsn := range []string{
		"postgres://tester:synthetic@db.neon.tech:5432/pocket_buddy_test?sslmode=require",
		"postgres://tester:synthetic@localhost:5432/pocket_buddy?sslmode=disable",
		"not-a-postgres-url",
	} {
		if err := validateTestDatabaseURL(dsn); err == nil {
			t.Fatalf("unsafe test database URL accepted")
		}
	}
}
