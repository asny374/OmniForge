package fastboot

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"unicode/utf8"

	"omniforge/internal/core/apperr"
)

type MemberDigest struct {
	Kind   string
	Bytes  int64
	SHA256 string
	Target string
}

// InspectInventory hashes the original tar streams during the preview pass.
// Ordinary previews do not retain an inventory or hash individual members.
func InspectInventory(ctx context.Context, source, scratch string, progress func(int)) (Preview, map[string]MemberDigest, error) {
	members := make(map[string]MemberDigest)
	preview, err := inspectArchive(ctx, source, scratch, progress, members)
	if err != nil {
		return Preview{}, nil, err
	}
	return preview, members, nil
}

func collectMembers(ctx context.Context, members map[string]MemberDigest, visit func(*tar.Header, io.Reader) error) func(*tar.Header, io.Reader) error {
	return func(hdr *tar.Header, body io.Reader) error {
		if hdr.Typeflag == tar.TypeDir {
			return nil
		}
		// Validate link names as identifiers only. Never resolve a target on disk.
		identifier := *hdr
		link := hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink
		if link {
			identifier.Typeflag = tar.TypeReg
		}
		name, ok := regularMember(&identifier)
		if !ok || !utf8.ValidString(name) || !utf8.ValidString(hdr.Linkname) {
			return apperr.New(apperr.CodeUnsupportedFormat, "线刷包含无法安全对比的条目。", hdr.Name)
		}
		if _, exists := members[name]; exists {
			return apperr.New(apperr.CodeCorruptedInput, "线刷包存在重复路径，无法唯一匹配。", name)
		}
		if len(members) >= 250000 || len(name) > 4096 || len(hdr.Linkname) > 4096 {
			return apperr.New(apperr.CodeUnsupportedFormat, "线刷包条目数量或路径长度超出对比上限。", name)
		}
		if link {
			kind := "symlink"
			if hdr.Typeflag == tar.TypeLink {
				kind = "hardlink"
			}
			members[name] = MemberDigest{Kind: kind, Target: hdr.Linkname}
			return nil
		}
		sum := sha256.New()
		input := io.TeeReader(&scanReader{ctx: ctx, source: body}, sum)
		if err := visit(hdr, input); err != nil {
			return err
		}
		// Finish the original tee. Buffered read-ahead by the preview has already
		// passed through the hash and must not be counted twice.
		if _, err := io.Copy(io.Discard, input); err != nil {
			return err
		}
		members[name] = MemberDigest{Kind: "file", Bytes: hdr.Size, SHA256: hex.EncodeToString(sum.Sum(nil))}
		return nil
	}
}
