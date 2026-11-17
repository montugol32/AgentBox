package dockerruntime

import "bytes"

type cappedBuffer struct {
	buffer    bytes.Buffer
	limit     int
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	originalSize := len(p)
	remaining := b.limit - b.buffer.Len()

	if len(p) > remaining {
		p = p[:remaining]
		b.truncated = true
	}
	if _, err := b.buffer.Write(p); err != nil {
		return 0, err
	}
	return originalSize, nil
}
