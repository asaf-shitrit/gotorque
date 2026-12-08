package jev

import (
	"os"
	"testing"
)

// TestMain runs this package's tests against Jev113 unless a test or the
// caller picks a build. Most tests here pin behaviour measured on Jev113's
// numbers (canary values, flag-rule guards, provider pin); tests of the
// default build set GOTORQUE_JEV_MODEL themselves.
func TestMain(m *testing.M) {
	if os.Getenv(EnvJevModel) == "" {
		_ = os.Setenv(EnvJevModel, Jev113)
	}
	os.Exit(m.Run())
}
