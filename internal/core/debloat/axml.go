// Package debloat provides read-only Android preinstalled app scanning,
// pure-Go APK AndroidManifest.xml package-name extraction, debloat checklist
// export, Magisk/KernelSU/APatch Systemless module ZIP generation, and safe
// worktree removal (Spec v3 Section 3.3, Section 4 & Section 5).
package debloat

import (
	"archive/zip"
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"
)

const maxManifestBytes = 4 << 20 // 4 MiB cap against zip bombs

// ManifestInfo holds fields parsed from an APK's binary AndroidManifest.xml.
type ManifestInfo struct {
	PackageName string
	VersionName string
	VersionCode string
}

// ReadAPKManifestInfo opens an APK ZIP archive and extracts the <manifest>
// package, versionName, and versionCode attributes from binary AndroidManifest.xml.
// On malformed, encrypted, or missing manifests it returns zero ManifestInfo.
func ReadAPKManifestInfo(apkPath string) ManifestInfo {
	zr, err := zip.OpenReader(apkPath)
	if err != nil {
		return ManifestInfo{}
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name != "AndroidManifest.xml" {
			continue
		}
		if f.UncompressedSize64 > maxManifestBytes {
			return ManifestInfo{}
		}
		rc, err := f.Open()
		if err != nil {
			return ManifestInfo{}
		}
		raw, readErr := io.ReadAll(io.LimitReader(rc, maxManifestBytes+1))
		_ = rc.Close()
		if readErr != nil || len(raw) == 0 || len(raw) > maxManifestBytes {
			return ManifestInfo{}
		}
		return parseAXMLManifest(raw)
	}
	return ManifestInfo{}
}

const (
	resXMLType             = 0x0003
	resStringPoolType      = 0x0001
	resXMLStartElementType = 0x0102
	resTypeString          = 0x03
	resTypeIntDec          = 0x10
	resTypeIntHex          = 0x11
	stringPoolUTF8Flag     = 1 << 8
)

func parseAXMLManifest(data []byte) ManifestInfo {
	if len(data) < 8 {
		return ManifestInfo{}
	}
	if binary.LittleEndian.Uint16(data[0:2]) != resXMLType {
		return ManifestInfo{}
	}
	headerSize := int(binary.LittleEndian.Uint16(data[2:4]))
	totalSize := int(binary.LittleEndian.Uint32(data[4:8]))
	if headerSize < 8 || headerSize > len(data) {
		return ManifestInfo{}
	}
	if totalSize > len(data) {
		totalSize = len(data)
	}

	var stringsPool []string
	offset := headerSize
	for offset+8 <= totalSize {
		chunkType := binary.LittleEndian.Uint16(data[offset : offset+2])
		chunkHeaderSize := int(binary.LittleEndian.Uint16(data[offset+2 : offset+4]))
		chunkSize := int(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		if chunkHeaderSize < 8 || chunkSize < chunkHeaderSize || offset+chunkSize > totalSize {
			break
		}
		chunk := data[offset : offset+chunkSize]
		switch chunkType {
		case resStringPoolType:
			if stringsPool == nil {
				stringsPool = parseAXMLStringPool(chunk)
			}
		case resXMLStartElementType:
			if info, found := parseAXMLStartElement(chunk, chunkHeaderSize, stringsPool); found {
				return info
			}
		}
		offset += chunkSize
	}
	return ManifestInfo{}
}

func parseAXMLStringPool(chunk []byte) []string {
	if len(chunk) < 28 {
		return nil
	}
	stringCount := int(binary.LittleEndian.Uint32(chunk[8:12]))
	flags := binary.LittleEndian.Uint32(chunk[16:20])
	stringsStart := int(binary.LittleEndian.Uint32(chunk[20:24]))
	if stringCount <= 0 || stringCount > 65536 || stringsStart < 28 || stringsStart > len(chunk) {
		return nil
	}
	if 28+stringCount*4 > stringsStart {
		return nil
	}
	isUTF8 := flags&stringPoolUTF8Flag != 0
	out := make([]string, stringCount)
	for i := 0; i < stringCount; i++ {
		relOff := int(binary.LittleEndian.Uint32(chunk[28+i*4 : 32+i*4]))
		pos := stringsStart + relOff
		if pos < stringsStart || pos >= len(chunk) {
			continue
		}
		if isUTF8 {
			out[i] = readAXMLUTF8String(chunk, pos)
		} else {
			out[i] = readAXMLUTF16String(chunk, pos)
		}
	}
	return out
}

func readAXMLUTF8String(buf []byte, pos int) string {
	// Skip UTF-16 char length (1 or 2 bytes)
	if pos >= len(buf) {
		return ""
	}
	if buf[pos]&0x80 != 0 {
		pos += 2
	} else {
		pos++
	}
	if pos >= len(buf) {
		return ""
	}
	var byteLen int
	if buf[pos]&0x80 != 0 {
		if pos+1 >= len(buf) {
			return ""
		}
		byteLen = (int(buf[pos]&0x7f) << 8) | int(buf[pos+1])
		pos += 2
	} else {
		byteLen = int(buf[pos])
		pos++
	}
	if byteLen < 0 || pos+byteLen > len(buf) {
		return ""
	}
	return string(buf[pos : pos+byteLen])
}

func readAXMLUTF16String(buf []byte, pos int) string {
	if pos+2 > len(buf) {
		return ""
	}
	first := int(binary.LittleEndian.Uint16(buf[pos : pos+2]))
	pos += 2
	charLen := first
	if first&0x8000 != 0 {
		if pos+2 > len(buf) {
			return ""
		}
		second := int(binary.LittleEndian.Uint16(buf[pos : pos+2]))
		pos += 2
		charLen = ((first & 0x7fff) << 16) | second
	}
	if charLen < 0 || pos+charLen*2 > len(buf) {
		return ""
	}
	units := make([]uint16, charLen)
	for i := 0; i < charLen; i++ {
		units[i] = binary.LittleEndian.Uint16(buf[pos+i*2 : pos+i*2+2])
	}
	return string(utf16.Decode(units))
}

func parseAXMLStartElement(chunk []byte, headerSize int, pool []string) (ManifestInfo, bool) {
	if len(chunk) < headerSize+20 || len(pool) == 0 {
		return ManifestInfo{}, false
	}
	ext := chunk[headerSize:]
	nameIdx := int32(binary.LittleEndian.Uint32(ext[4:8]))
	if nameIdx < 0 || int(nameIdx) >= len(pool) || pool[nameIdx] != "manifest" {
		return ManifestInfo{}, false
	}
	attrStart := int(binary.LittleEndian.Uint16(ext[8:10]))
	attrSize := int(binary.LittleEndian.Uint16(ext[10:12]))
	attrCount := int(binary.LittleEndian.Uint16(ext[12:14]))
	if attrSize < 20 || attrCount < 0 || attrCount > 256 {
		return ManifestInfo{}, false
	}
	var info ManifestInfo
	for i := 0; i < attrCount; i++ {
		pos := headerSize + attrStart + i*attrSize
		if pos+20 > len(chunk) {
			break
		}
		attrNameIdx := int32(binary.LittleEndian.Uint32(chunk[pos+4 : pos+8]))
		rawValIdx := int32(binary.LittleEndian.Uint32(chunk[pos+8 : pos+12]))
		valType := chunk[pos+15]
		valData := binary.LittleEndian.Uint32(chunk[pos+16 : pos+20])
		if attrNameIdx < 0 || int(attrNameIdx) >= len(pool) {
			continue
		}
		attrName := pool[attrNameIdx]
		strVal := func() string {
			if rawValIdx >= 0 && int(rawValIdx) < len(pool) {
				return strings.TrimSpace(pool[rawValIdx])
			}
			if valType == resTypeString && int(valData) < len(pool) {
				return strings.TrimSpace(pool[valData])
			}
			return ""
		}
		switch attrName {
		case "package":
			info.PackageName = strVal()
		case "versionName":
			info.VersionName = strVal()
		case "versionCode":
			if valType == resTypeIntDec || valType == resTypeIntHex {
				info.VersionCode = fmt.Sprintf("%d", int32(valData))
			} else if s := strVal(); s != "" {
				info.VersionCode = s
			}
		}
	}
	return info, true
}
