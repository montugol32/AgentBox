package checkpoint

import (
	"archive/tar"
	"bytes"
	"fmt"
	"io"
	"time"
)

func PrepareRestoreArchive(data []byte) ([]byte, error) {
	if err := ValidateArchive(data); err != nil {
		return nil, err
	}

	reader := tar.NewReader(bytes.NewReader(data))
	var output bytes.Buffer
	writer := tar.NewWriter(&output)

	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read restore source: %w", err)
		}

		kind := byte(tar.TypeReg)
		mode := int64(0o644) | (header.Mode & 0o111)

		if header.Typeflag == tar.TypeDir {
			kind = tar.TypeDir
			mode = 0o755
		}

		cleanHeader := &tar.Header{
			Name:     header.Name,
			Typeflag: kind,
			Size:     header.Size,
			Mode:     mode,
			Uid:      65534,
			Gid:      65534,
			ModTime:  time.Unix(0, 0),
		}

		if err := writer.WriteHeader(cleanHeader); err != nil {
			return nil, fmt.Errorf("write restore header: %w", err)
		}

		if _, err := io.Copy(writer, reader); err != nil {
			return nil, fmt.Errorf("copy restore payload: %w", err)
		}
	}

	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("finish restore archive: %w", err)
	}

	prepared := output.Bytes()
	if err := ValidateArchive(prepared); err != nil {
		return nil, fmt.Errorf("validate prepared archive: %w", err)
	}

	return prepared, nil
}
