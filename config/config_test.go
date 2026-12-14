package config

import (
	"os"
	"strings"
	"testing"
)

// TestLoadConfigDoesNotPrintThePassword checks that starting an app does not
// write the admin password to its output.
func TestLoadConfigDoesNotPrintThePassword(t *testing.T) {
	//GIVEN: a password set in the environment and output being recorded.
	t.Setenv("BACKOFFICE_BASIC_AUTH_PASS", "hunter2-password")
	file, err := os.CreateTemp(t.TempDir(), "output")
	if err != nil {
		t.Fatalf("creating output file: %v", err)
	}
	stdout := os.Stdout
	os.Stdout = file
	t.Cleanup(func() { os.Stdout = stdout })

	//WHEN: the configuration is loaded.
	LoadConfig()

	//THEN: the password is not in the output.
	output, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatalf("reading output: %v", err)
	}
	if strings.Contains(string(output), "hunter2-password") {
		t.Fatal("the password was printed")
	}
}
