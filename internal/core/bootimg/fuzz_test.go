package bootimg

import (
	"encoding/binary"
	"testing"
)

func buildSyntheticBootSeed() []byte {
	ramdisk, err := EncodeRamdiskEntries([]CPIOEntry{
		{Name: "init", Mode: 0o100755, Data: []byte("#!/bin/sh\n")},
	}, "gzip")
	if err != nil {
		return []byte("ANDROID!")
	}
	pb := &ParsedBoot{
		Info: BootInfo{
			HeaderVersion: 3,
			PageSize:      4096,
			Cmdline:       "console=tty0",
		},
		Kernel:  []byte("Linux version 6.1.0\x00"),
		Ramdisk: ramdisk,
	}
	raw, err := pb.Build(16 << 10)
	if err != nil {
		return []byte("ANDROID!")
	}
	return raw
}

func buildSyntheticVendorBootSeed() []byte {
	buf := make([]byte, 4096)
	copy(buf[0:8], "VNDRBOOT")
	binary.LittleEndian.PutUint32(buf[8:12], 3)     // header_version
	binary.LittleEndian.PutUint32(buf[12:16], 4096) // page_size
	return buf
}

func FuzzParseBootAndVendorBoot(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte("ANDROID!"))
	f.Add(buildSyntheticBootSeed())
	f.Add(buildSyntheticVendorBootSeed())
	if cpio, err := EncodeRamdiskEntries([]CPIOEntry{{Name: "a", Mode: 0o100644, Data: []byte("ok")}}, "raw"); err == nil {
		f.Add(cpio)
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 256<<10 {
			return
		}
		_, _ = ParseBytes(data, "fuzz-boot.img")
		_, _ = ParseVendorBootBytes(data, "fuzz-vendor_boot.img")
		_, _ = ParseNewcCPIO(data)
	})
}
