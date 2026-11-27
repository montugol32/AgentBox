package main

import (
	"os"
	"strings"
	"testing"
)

func TestLoadExecutionLimit(t *testing.T) {
	const key = "AGENTBOX_MAX_EXECUTIONS"
	tests := []struct {
		name    string
		value   string
		unset   bool
		want    int
		wantErr bool
	}{
		{name: "unset uses default", unset: true, want: 2},
		{name: "one execution", value: "1", want: 1},
		{name: "custom limit", value: "4", want: 4},
		{name: "empty", value: "", wantErr: true},
		{name: "zero", value: "0", wantErr: true},
		{name: "negative", value: "-1", wantErr: true},
		{name: "nonnumeric", value: "many", wantErr: true},
		{name: "fractional", value: "1.5", wantErr: true},
		{name: "whitespace", value: " 2 ", wantErr: true},
		{name: "integer overflow", value: strings.Repeat("9", 100), wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Setenv restores the original environment after each case.
			// These tests must remain sequential because they change process state.
			t.Setenv(key, tt.value)
			if tt.unset {
				if err := os.Unsetenv(key); err != nil {
					t.Fatal(err)
				}
			}

			got, err := loadExecutionLimit()
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr = %t", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("limit = %d, want %d", got, tt.want)
			}
			if err != nil && !strings.Contains(err.Error(), key) {
				t.Errorf("error does not identify the setting: %v", err)
			}
		})
	}
}

func TestLoadSandboxLimit(t *testing.T) {
	const key = "AGENTBOX_MAX_SANDBOXES"
	tests := []struct {
		name    string
		value   string
		unset   bool
		want    int
		wantErr bool
	}{
		{name: "unset uses default", unset: true, want: 10},
		{name: "one sandbox", value: "1", want: 1},
		{name: "custom limit", value: "20", want: 20},
		{name: "empty", value: "", wantErr: true},
		{name: "zero", value: "0", wantErr: true},
		{name: "negative", value: "-1", wantErr: true},
		{name: "nonnumeric", value: "many", wantErr: true},
		{name: "fractional", value: "1.5", wantErr: true},
		{name: "whitespace", value: " 2 ", wantErr: true},
		{name: "integer overflow", value: strings.Repeat("9", 100), wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(key, tt.value)
			if tt.unset {
				if err := os.Unsetenv(key); err != nil {
					t.Fatal(err)
				}
			}

			got, err := loadSandboxLimit()
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr = %t", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("limit = %d, want %d", got, tt.want)
			}
			if err != nil && !strings.Contains(err.Error(), key) {
				t.Errorf("error does not identify the setting: %v", err)
			}
		})
	}
}

func TestRunRejectsInvalidSandboxCapacityBeforeInitialization(t *testing.T) {
	tests := []struct {
		name      string
		limit     string
		unset     bool
		warm      string
		wantError string
	}{
		{name: "invalid limit", limit: "0", warm: "0",
			wantError: "AGENTBOX_MAX_SANDBOXES must be a positive integer"},
		{name: "warm pool exceeds explicit limit", limit: "1", warm: "2",
			wantError: "AGENTBOX_WARM_POOL_SIZE (2) must not exceed AGENTBOX_MAX_SANDBOXES (1)"},
		{name: "warm pool exceeds default limit", unset: true, warm: "11",
			wantError: "AGENTBOX_WARM_POOL_SIZE (11) must not exceed AGENTBOX_MAX_SANDBOXES (10)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("AGENTBOX_MAX_EXECUTIONS", "2")
			t.Setenv("AGENTBOX_WARM_POOL_SIZE", tt.warm)
			t.Setenv("AGENTBOX_MAX_SANDBOXES", tt.limit)
			if tt.unset {
				if err := os.Unsetenv("AGENTBOX_MAX_SANDBOXES"); err != nil {
					t.Fatal(err)
				}
			}
			// A regression must fail locally instead of contacting a Docker daemon.
			t.Setenv("DOCKER_HOST", "invalid://configuration-test")
			if err := run(); err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("run error = %v, want %q", err, tt.wantError)
			}
			if _, err := os.Stat("artifacts"); !os.IsNotExist(err) {
				t.Fatalf("configuration rejection initialized artifacts: stat error = %v", err)
			}
		})
	}
}
