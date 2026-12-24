package main

import (
	"os"
	"testing"

	"gorm.io/gorm/logger"
)

func TestMain(m *testing.M) {
	// GORM's default test logger includes bound SQL values in error traces.
	// Keep CI output from exposing session/token hashes or financial test data.
	logger.Default = logger.Default.LogMode(logger.Silent)
	os.Exit(m.Run())
}
