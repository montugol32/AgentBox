package main

import (
	"strings"
	"testing"
)

func TestValidSandboxID(t *testing.T) {
	tests := []struct {
		name string
		id   string
		want bool
	}{
		{name: "all hexadecimal characters", id: testSandboxID, want: true},
		{name: "letters c through f", id: strings.Repeat("cdef", 16), want: true},
		{name: "empty", id: ""},
		{name: "short ID", id: testSandboxID[:12]},
		{name: "63 characters", id: testSandboxID[:63]},
		{name: "65 characters", id: testSandboxID + "0"},
		{name: "uppercase", id: strings.ToUpper(testSandboxID)},
		{name: "nonhex letter", id: strings.Repeat("a", 63) + "g"},
		{name: "space", id: strings.Repeat("a", 63) + " "},
		{name: "container name", id: "agentbox-example"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := validSandboxID(tt.id); got != tt.want {
				t.Errorf("validSandboxID(%q) = %t, want %t", tt.id, got, tt.want)
			}
		})
	}
}
