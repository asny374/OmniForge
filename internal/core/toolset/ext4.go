package toolset

import (
	_ "embed"
	"path/filepath"
)

//go:embed assets/ext4-tools-win64.zip
var ext4ToolsZip []byte

const Ext4ToolsVersion = "e2fsprogs-1.47.4-debugfs-1.44.5-win64"

var ext4Specs = []BinarySpec{
	{Name: "e2fsprogs.exe", SHA256: "254e9260e9b1170e34fb27cff893d1294cadacaf42257e2dd145d8e786c558b2", Role: "mke2fs 与只读 e2fsck"},
	{Name: "debugfs.exe", SHA256: "cb2228400b88b60e685d7ca8815b7f3d7773aeb53f2943586545b66568dd745a", Role: "ext4 安全扩展属性写入"},
	{Name: "cygblkid-1.dll", SHA256: "c648a92c3881e904abaff5369917bb8dd0cecfafc5cccd93c0fc30e670e311d3"},
	{Name: "cygcom_err-2.dll", SHA256: "8d7451ebc8bd8601d9116c4873d4a8b0ea5fc2d9c2330716180efeeb2ae7045b"},
	{Name: "cyge2p-2.dll", SHA256: "b6fc78c540f69f3c47cbfedcea34c608bb6217dca9684e0ea274eb486f1f8ace"},
	{Name: "cygext2fs-2.dll", SHA256: "9d7ba40ac9eee500f6590eb68a9d9a19e7a5a57a6df0e625432d22838968b1ae"},
	{Name: "cyggcc_s-seh-1.dll", SHA256: "bbb18620491599a93676a96c67ab986c3e5a592ba1bbdfb43abf2f26ab09c1ba"},
	{Name: "cygiconv-2.dll", SHA256: "20c86120799424c45a981ffa4b3bfe8a99204845633b6c3c6dda06770fdbb7e8"},
	{Name: "cygintl-8.dll", SHA256: "4e8159a9eba4ccd4c73864e74d0ad6811598e84ad7e23c27a3cf0dc9da5e183e"},
	{Name: "cygss-2.dll", SHA256: "29728a0cfbb09e850547b6787b0b6881a9273483548f0a400981ad2226bb74ed"},
	{Name: "cyguuid-1.dll", SHA256: "53cf0bd45e4a3e8cde1ca30b0a0797055286a56ad9c271d4903b971da7354fcb"},
	{Name: "cygwin1.dll", SHA256: "d5562774ec1475bd1dab84c5249b273e60cc53e6aa968981414a4d6a3f8e2bfd"},
	{Name: "CYGWIN-SOURCE.md", SHA256: "9789b3e74f0356a293aefcd9e20a059d43ba96355a776da8c69dbd0ea2afceb5"},
	{Name: "NOTICE.txt", SHA256: "8aae5aa77df253832f26a71aee6400e0bab2ed2495b7f1ba1bcaf70271c33a46"},
}

type Ext4Paths struct {
	E2fsprogsExe string
	DebugfsExe   string
}

func (m *Manager) EnsureExt4Tools(root string) (Ext4Paths, error) {
	dir, err := m.ensureSuite(root, Ext4ToolsVersion, ext4ToolsZip, ext4Specs)
	if err != nil {
		return Ext4Paths{}, err
	}
	return Ext4Paths{
		E2fsprogsExe: filepath.Join(dir, "e2fsprogs.exe"),
		DebugfsExe:   filepath.Join(dir, "debugfs.exe"),
	}, nil
}
