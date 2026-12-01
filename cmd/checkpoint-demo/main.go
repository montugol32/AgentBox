package main

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"path/filepath"
	"time"

	"github.com/montugol32/rekiln/internal/checkpoint"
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
		context.Background(), 30*time.Second,
	)
	defer cancel()

	id, err := runtime.Create(ctx)
	if err != nil {
		return err
	}
	fmt.Println("Created:", id)

	defer func() {
		cleanupCtx, cancel := context.WithTimeout(
			context.Background(), 10*time.Second,
		)
		defer cancel()

		err := runtime.Remove(cleanupCtx, id)
		if err != nil && !errors.Is(err, dockerruntime.ErrSandboxNotFound) {
			runErr = errors.Join(runErr, err)
			return
		}
		fmt.Println("cleanup completed")
	}()

	if err := runtime.Start(ctx, id); err != nil {
		return err
	}

	writeVersion := func(version string) error {
		result, err := runtime.Execute(ctx, id, []string{
			"sh", "-c",
			`printf '%s\n' "$1" > /workspace/demo.txt`,
			"write-version", version,
		})
		if err != nil {
			return err
		}
		if result.ExitCode != 0 {
			return fmt.Errorf("write failed: %s", result.Stderr)
		}
		return nil
	}

	if err := writeVersion("version-1"); err != nil {
		return err
	}

	archive, err := runtime.ExportWorkspace(ctx, id)
	if err != nil {
		return err
	}

	storeDirectory := filepath.Join("artifacts", "checkpoints")

	store, err := checkpoint.NewStore(storeDirectory)
	if err != nil {
		return err
	}

	checkpointID, err := store.Save(archive)
	if err != nil {
		return err
	}

	fmt.Println("Checkpoint ID:", checkpointID)
	fmt.Println("Checkpoint file:",
		filepath.Join(storeDirectory, checkpointID+".tar"))

	fmt.Println("Archive bytes:", len(archive))

	if err := writeVersion("version-2"); err != nil {
		return err
	}

	live, err := runtime.Execute(ctx, id, []string{
		"cat", "/workspace/demo.txt",
	})
	if err != nil {
		return err
	}
	if live.ExitCode != 0 || live.Stdout != "version-2\n" {
		return fmt.Errorf("live file does not contain version 2")
	}

	// Reopen the store to demonstrate persistence beyond one Store instance.
	reopened, err := checkpoint.NewStore(storeDirectory)
	if err != nil {
		return err
	}

	loadedArchive, err := reopened.Load(checkpointID)
	if err != nil {
		return err
	}

	if !bytes.Equal(loadedArchive, archive) {
		return fmt.Errorf("persisted checkpoint differs from exported archive")
	}

	reader := tar.NewReader(bytes.NewReader(loadedArchive))
	found := false

	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read archive: %w", err)
		}

		fmt.Printf("Archive entry: %q (%d bytes)\n",
			header.Name, header.Size)

		if header.Name != "workspace/demo.txt" {
			continue
		}

		content, err := io.ReadAll(reader)
		if err != nil {
			return err
		}
		if string(content) != "version-1\n" {
			return fmt.Errorf("archive does not contain version 1")
		}
		found = true
	}

	if !found {
		return fmt.Errorf("demo.txt was not found in archive")
	}
	restoredID, err := runtime.CreateFromCheckpoint(ctx, loadedArchive)
	if err != nil {
		return fmt.Errorf("restore checkpoint: %w", err)
	}
	fmt.Println("Restored container:", restoredID)

	// The caller owns the restored container, including cleanup if startup fails.
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(
			context.Background(), 10*time.Second,
		)
		defer cancel()

		err := runtime.Remove(cleanupCtx, restoredID)
		if err != nil && !errors.Is(err, dockerruntime.ErrSandboxNotFound) {
			runErr = errors.Join(runErr,
				fmt.Errorf("cleanup restored sandbox: %w", err))
			return
		}
		fmt.Println("restored sandbox cleanup completed")
	}()

	if err := runtime.Start(ctx, restoredID); err != nil {
		return fmt.Errorf("start restored sandbox: %w", err)
	}

	restored, err := runtime.Execute(ctx, restoredID, []string{
		"cat", "/workspace/demo.txt",
	})
	if err != nil {
		return err
	}
	if restored.ExitCode != 0 || restored.Stdout != "version-1\n" {
		return fmt.Errorf(
			"restored content mismatch: exit=%d stdout=%q stderr=%q",
			restored.ExitCode, restored.Stdout, restored.Stderr,
		)
	}
	fmt.Println("PASS: restored sandbox contains version-1")

	// Writing as the sandbox user also checks restored file permissions.
	changed, err := runtime.Execute(ctx, restoredID, []string{
		"sh", "-c",
		`printf 'restored-only\n' > /workspace/demo.txt && cat /workspace/demo.txt`,
	})
	if err != nil {
		return err
	}
	if changed.ExitCode != 0 || changed.Stdout != "restored-only\n" {
		return fmt.Errorf(
			"restored workspace is not writable: exit=%d stdout=%q stderr=%q",
			changed.ExitCode, changed.Stdout, changed.Stderr,
		)
	}

	original, err := runtime.Execute(ctx, id, []string{
		"cat", "/workspace/demo.txt",
	})
	if err != nil {
		return err
	}
	if original.ExitCode != 0 || original.Stdout != "version-2\n" {
		return fmt.Errorf("original workspace changed after restored sandbox write")
	}

	fmt.Println("PASS: restored workspace is writable and isolated")
	return nil
}
