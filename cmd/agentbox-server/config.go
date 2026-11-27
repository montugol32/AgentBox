package main

import (
	"fmt"
	"os"
	"strconv"
)

func loadExecutionLimit() (int, error) {
	const defaultLimit = 2

	value, exists := os.LookupEnv("AGENTBOX_MAX_EXECUTIONS")
	if !exists {
		return defaultLimit, nil
	}

	limit, err := strconv.Atoi(value)
	if err != nil || limit < 1 {
		return 0, fmt.Errorf("AGENTBOX_MAX_EXECUTIONS must be a positive integer; got %q", value)
	}

	return limit, nil
}

func loadWarmPoolSize() (int, error) {
	value, exists := os.LookupEnv("AGENTBOX_WARM_POOL_SIZE")
	if !exists {
		return 0, nil
	}

	size, err := strconv.Atoi(value)
	if err != nil || size < 0 {
		return 0, fmt.Errorf("AGENTBOX_WARM_POOL_SIZE must be a nonnegative integer; got %q", value)
	}

	return size, nil
}

func loadSandboxLimit() (int, error) {
	const defaultLimit = 10

	value, exists := os.LookupEnv("AGENTBOX_MAX_SANDBOXES")
	if !exists {
		return defaultLimit, nil
	}

	limit, err := strconv.Atoi(value)
	if err != nil || limit < 1 {
		return 0, fmt.Errorf(
			"AGENTBOX_MAX_SANDBOXES must be a positive integer; got %q",
			value,
		)
	}

	return limit, nil
}
