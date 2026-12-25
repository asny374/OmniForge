package toolset

import (
	_ "embed"
	"path/filepath"
)

//go:embed assets/partition-tools-android15-r25-win32.zip
var partitionToolsZip []byte

const PartitionToolsVersion = "android-15.0.0_r25-rprop-5e92a5d-win32"

var partitionSpecs = []BinarySpec{
	{Name: "lpdumps.exe", SHA256: "1dc8385534cd9a849750e42be04ce0af2af1ce0c89074e8b88947cbd36035d23", Role: "AOSP lpdump Windows 移植版"},
	{Name: "lpmake.exe", SHA256: "602d59d2670f6dccfef81d854444aafe2cac7995d07e22158271bef65accaf3d", Role: "AOSP lpmake Windows 移植版"},
}

type PartitionPaths struct {
	DumpExe string
	MakeExe string
}

func (m *Manager) EnsurePartitionTools(root string) (PartitionPaths, error) {
	dir, err := m.ensureSuite(root, PartitionToolsVersion, partitionToolsZip, partitionSpecs)
	if err != nil {
		return PartitionPaths{}, err
	}
	return PartitionPaths{
		DumpExe: filepath.Join(dir, "lpdumps.exe"),
		MakeExe: filepath.Join(dir, "lpmake.exe"),
	}, nil
}
