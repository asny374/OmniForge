package oppo

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func FuzzParseOFPAndOPS(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte(`<Conf><Program><program filename="boot.img" start_sector="0" file_size="4096" /></Program></Conf>`))
	f.Add([]byte(`<Setting><SAHARA><File Path="prog.elf" FileOffsetInSrc="0" SizeInByteInSrc="512" /></SAHARA></Setting>`))
	f.Add(make([]byte, 1024))

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			return
		}
		_, _ = parseOFPQCXML(data, 0x200)
		_, _ = parseOPSXML(data)

		if len(data) >= 32 {
			tmpPath := filepath.Join(t.TempDir(), "fuzz.ofp")
			if err := os.WriteFile(tmpPath, data, 0o644); err == nil {
				_, _ = InspectPackage(context.Background(), tmpPath, KeyOptions{})
			}
		}
	})
}
