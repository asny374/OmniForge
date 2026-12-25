package superimage

import (
	"bytes"
	"context"
	"io"
	"testing"
)

func FuzzProbeSuperMetadata(f *testing.F) {
	superImg, _ := fixture()
	f.Add([]byte{})
	f.Add(make([]byte, 4096))
	f.Add(superImg)

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 256<<10 {
			return
		}
		region := io.NewSectionReader(bytes.NewReader(data), 0, int64(len(data)))
		_, _ = ProbeRegion(context.Background(), region)
	})
}
