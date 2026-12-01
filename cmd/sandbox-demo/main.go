package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	dockerruntime "github.com/montugol32/rekiln/internal/runtime/docker"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() (runErr error) {
	runtime, err := dockerruntime.New()
	if err != nil {
		return err
	}
	defer runtime.Close()

	ctx, cancel := context.WithTimeout(
		context.Background(),
		30*time.Second,
	)
	defer cancel()

	id, err := runtime.Create(ctx)
	if err != nil {
		return err
	}
	fmt.Println("created:", id)

	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(
			context.Background(),
			10*time.Second,
		)
		defer cleanupCancel()

		if err := runtime.Remove(cleanupCtx, id); err != nil {
			if !errors.Is(err, dockerruntime.ErrSandboxNotFound) {
				runErr = errors.Join(runErr, err)
			}
			return
		}
		fmt.Println("removed:", id)
	}()

	if err := runtime.Start(ctx, id); err != nil {
		return err
	}
	fmt.Println("started:", id)

	result, err := runtime.Execute(ctx, id, []string{
		"sh", "-c",
		`echo "hello";echo "example error" >&2;exit 7`,
	})
	if err != nil {
		return err
	}
	fmt.Printf("stdout: %q\n", result.Stdout)
	fmt.Printf("stderr: %q\n", result.Stderr)
	fmt.Printf("exit code: %d\n", result.ExitCode)
	return nil
}
