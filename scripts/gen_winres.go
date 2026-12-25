//go:build ignore

// gen_winres generates a Windows x64 COFF (.syso) resource object containing
// an application icon (RT_GROUP_ICON + RT_ICON) and a VS_VERSION_INFO block
// (RT_VERSION) using only the Go standard library.
package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode/utf16"
)

type icoImage struct {
	width      byte
	height     byte
	colorCount byte
	reserved   byte
	planes     uint16
	bitCount   uint16
	data       []byte
}

func parseICO(raw []byte) ([]icoImage, error) {
	if len(raw) < 6 {
		return nil, fmt.Errorf("ico file too small: %d bytes", len(raw))
	}
	reserved := binary.LittleEndian.Uint16(raw[0:2])
	imgType := binary.LittleEndian.Uint16(raw[2:4])
	count := int(binary.LittleEndian.Uint16(raw[4:6]))
	if reserved != 0 || imgType != 1 || count <= 0 {
		return nil, fmt.Errorf("invalid ico header: reserved=%d type=%d count=%d", reserved, imgType, count)
	}
	if len(raw) < 6+count*16 {
		return nil, fmt.Errorf("ico directory truncated")
	}
	images := make([]icoImage, 0, count)
	for i := 0; i < count; i++ {
		off := 6 + i*16
		size := binary.LittleEndian.Uint32(raw[off+8 : off+12])
		dataOff := binary.LittleEndian.Uint32(raw[off+12 : off+16])
		if uint64(dataOff)+uint64(size) > uint64(len(raw)) || size == 0 {
			return nil, fmt.Errorf("ico entry %d out of bounds", i)
		}
		images = append(images, icoImage{
			width:      raw[off+0],
			height:     raw[off+1],
			colorCount: raw[off+2],
			reserved:   raw[off+3],
			planes:     binary.LittleEndian.Uint16(raw[off+4 : off+6]),
			bitCount:   binary.LittleEndian.Uint16(raw[off+6 : off+8]),
			data:       raw[dataOff : dataOff+size],
		})
	}
	return images, nil
}

func buildGroupIconData(images []icoImage) []byte {
	buf := new(bytes.Buffer)
	_ = binary.Write(buf, binary.LittleEndian, uint16(0))            // idReserved
	_ = binary.Write(buf, binary.LittleEndian, uint16(1))            // idType (1 = icon)
	_ = binary.Write(buf, binary.LittleEndian, uint16(len(images)))  // idCount
	for i, img := range images {
		planes := img.planes
		if planes == 0 {
			planes = 1
		}
		bitCount := img.bitCount
		if bitCount == 0 {
			bitCount = 32
		}
		buf.WriteByte(img.width)
		buf.WriteByte(img.height)
		buf.WriteByte(img.colorCount)
		buf.WriteByte(0)
		_ = binary.Write(buf, binary.LittleEndian, planes)
		_ = binary.Write(buf, binary.LittleEndian, bitCount)
		_ = binary.Write(buf, binary.LittleEndian, uint32(len(img.data)))
		_ = binary.Write(buf, binary.LittleEndian, uint16(i+1)) // nID matching RT_ICON ID
	}
	return buf.Bytes()
}

func parseFixedVersion(ver string) (major, minor, patch, build uint16) {
	core := ver
	if idx := strings.IndexAny(core, "-+"); idx >= 0 {
		core = core[:idx]
	}
	parts := strings.Split(core, ".")
	nums := [4]uint16{}
	for i := 0; i < len(parts) && i < 4; i++ {
		if n, err := strconv.ParseUint(parts[i], 10, 16); err == nil {
			nums[i] = uint16(n)
		}
	}
	return nums[0], nums[1], nums[2], nums[3]
}

func utf16Null(s string) []byte {
	u := utf16.Encode([]rune(s))
	u = append(u, 0)
	buf := make([]byte, len(u)*2)
	for i, v := range u {
		binary.LittleEndian.PutUint16(buf[i*2:], v)
	}
	return buf
}

func pad4(buf *bytes.Buffer) {
	for buf.Len()%4 != 0 {
		buf.WriteByte(0)
	}
}

func makeVersionBlock(key string, wType uint16, value []byte, valueLenWords uint16, children [][]byte) []byte {
	buf := new(bytes.Buffer)
	_ = binary.Write(buf, binary.LittleEndian, uint16(0)) // wLength placeholder
	_ = binary.Write(buf, binary.LittleEndian, valueLenWords)
	_ = binary.Write(buf, binary.LittleEndian, wType)
	buf.Write(utf16Null(key))
	pad4(buf)
	if len(value) > 0 {
		buf.Write(value)
	}
	for _, ch := range children {
		pad4(buf)
		buf.Write(ch)
	}
	out := buf.Bytes()
	binary.LittleEndian.PutUint16(out[0:2], uint16(len(out)))
	return out
}

func makeStringEntry(key, val string) []byte {
	valBytes := utf16Null(val)
	// For string entries (wType=1), wValueLength is the length in WCHARs including NUL.
	return makeVersionBlock(key, 1, valBytes, uint16(len(valBytes)/2), nil)
}

func buildVersionInfoData(version, productName, fileDesc string) []byte {
	maj, min, pat, bld := parseFixedVersion(version)

	fixed := new(bytes.Buffer)
	_ = binary.Write(fixed, binary.LittleEndian, uint32(0xFEEF04BD))                      // dwSignature
	_ = binary.Write(fixed, binary.LittleEndian, uint32(0x00010000))                      // dwStrucVersion
	_ = binary.Write(fixed, binary.LittleEndian, (uint32(maj)<<16)|uint32(min))           // dwFileVersionMS
	_ = binary.Write(fixed, binary.LittleEndian, (uint32(pat)<<16)|uint32(bld))           // dwFileVersionLS
	_ = binary.Write(fixed, binary.LittleEndian, (uint32(maj)<<16)|uint32(min))           // dwProductVersionMS
	_ = binary.Write(fixed, binary.LittleEndian, (uint32(pat)<<16)|uint32(bld))           // dwProductVersionLS
	_ = binary.Write(fixed, binary.LittleEndian, uint32(0x3F))                            // dwFileFlagsMask
	_ = binary.Write(fixed, binary.LittleEndian, uint32(0))                               // dwFileFlags
	_ = binary.Write(fixed, binary.LittleEndian, uint32(0x00040004))                      // dwFileOS (VOS_NT_WINDOWS32)
	_ = binary.Write(fixed, binary.LittleEndian, uint32(0x00000001))                      // dwFileType (VFT_APP)
	_ = binary.Write(fixed, binary.LittleEndian, uint32(0))                               // dwFileSubtype
	_ = binary.Write(fixed, binary.LittleEndian, uint32(0))                               // dwFileDateMS
	_ = binary.Write(fixed, binary.LittleEndian, uint32(0))                               // dwFileDateLS

	strEntries := [][]byte{
		makeStringEntry("CompanyName", productName),
		makeStringEntry("FileDescription", fileDesc),
		makeStringEntry("FileVersion", version),
		makeStringEntry("InternalName", productName),
		makeStringEntry("OriginalFilename", productName+".exe"),
		makeStringEntry("ProductName", productName),
		makeStringEntry("ProductVersion", version),
	}
	stringTable := makeVersionBlock("040904B0", 1, nil, 0, strEntries)
	stringFileInfo := makeVersionBlock("StringFileInfo", 1, nil, 0, [][]byte{stringTable})

	transVal := make([]byte, 4)
	binary.LittleEndian.PutUint16(transVal[0:2], 0x0409) // US English
	binary.LittleEndian.PutUint16(transVal[2:4], 0x04B0) // Unicode
	varEntry := makeVersionBlock("Translation", 0, transVal, uint16(len(transVal)), nil)
	varFileInfo := makeVersionBlock("VarFileInfo", 1, nil, 0, [][]byte{varEntry})

	fixedBytes := fixed.Bytes()
	return makeVersionBlock("VS_VERSION_INFO", 0, fixedBytes, uint16(len(fixedBytes)), [][]byte{stringFileInfo, varFileInfo})
}

func buildAppManifestXML(version, productName string) []byte {
	maj, min, pat, bld := parseFixedVersion(version)
	asmVer := fmt.Sprintf("%d.%d.%d.%d", maj, min, pat, bld)
	xml := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity version="%s" processorArchitecture="amd64" name="%s" type="win32"/>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application>
      <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
    </application>
  </compatibility>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <longPathAware xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">true</longPathAware>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2</dpiAwareness>
    </windowsSettings>
  </application>
</assembly>
`, asmVer, productName)
	return []byte(xml)
}

type resLeaf struct {
	typeID uint32
	nameID uint32
	langID uint32
	data   []byte
}

func buildRsrcSection(leaves []resLeaf) ([]byte, []uint32) {
	// Group leaves by typeID (sorted ascending: 3, 14, 16) then nameID.
	type nameGroup struct {
		nameID uint32
		leaves []resLeaf
	}
	type typeGroup struct {
		typeID uint32
		names  []*nameGroup
	}
	var types []*typeGroup
	findType := func(id uint32) *typeGroup {
		for _, tg := range types {
			if tg.typeID == id {
				return tg
			}
		}
		tg := &typeGroup{typeID: id}
		types = append(types, tg)
		return tg
	}
	for _, leaf := range leaves {
		tg := findType(leaf.typeID)
		var ng *nameGroup
		for _, existing := range tg.names {
			if existing.nameID == leaf.nameID {
				ng = existing
				break
			}
		}
		if ng == nil {
			ng = &nameGroup{nameID: leaf.nameID}
			tg.names = append(tg.names, ng)
		}
		ng.leaves = append(ng.leaves, leaf)
	}

	// Calculate directory layout sizes:
	// - Root directory: 16 + 8*len(types)
	// - Type directories: for each type, 16 + 8*len(tg.names)
	// - Name directories: for each name, 16 + 8*len(ng.leaves)
	// - Data entries: 16 * totalLeaves
	// - Raw data payloads (4-byte aligned)
	totalNames := 0
	totalLeaves := 0
	for _, tg := range types {
		totalNames += len(tg.names)
		for _, ng := range tg.names {
			totalLeaves += len(ng.leaves)
		}
	}

	rootDirSize := uint32(16 + 8*len(types))
	typeDirOffsets := make([]uint32, len(types))
	cur := rootDirSize
	for i, tg := range types {
		typeDirOffsets[i] = cur
		cur += uint32(16 + 8*len(tg.names))
	}
	nameDirOffsets := make([]uint32, 0, totalNames)
	for _, tg := range types {
		for _, ng := range tg.names {
			nameDirOffsets = append(nameDirOffsets, cur)
			cur += uint32(16 + 8*len(ng.leaves))
		}
	}
	dataEntryStart := cur
	cur += uint32(16 * totalLeaves)
	for cur%4 != 0 {
		cur++
	}
	payloadStart := cur

	buf := new(bytes.Buffer)
	writeDirHeader := func(numIDEntries int) {
		_ = binary.Write(buf, binary.LittleEndian, uint32(0)) // Characteristics
		_ = binary.Write(buf, binary.LittleEndian, uint32(0)) // TimeDateStamp
		_ = binary.Write(buf, binary.LittleEndian, uint16(0)) // MajorVersion
		_ = binary.Write(buf, binary.LittleEndian, uint16(0)) // MinorVersion
		_ = binary.Write(buf, binary.LittleEndian, uint16(0)) // NumberOfNamedEntries
		_ = binary.Write(buf, binary.LittleEndian, uint16(numIDEntries))
	}

	// 1. Root directory
	writeDirHeader(len(types))
	for i, tg := range types {
		_ = binary.Write(buf, binary.LittleEndian, tg.typeID)
		_ = binary.Write(buf, binary.LittleEndian, uint32(0x80000000)|typeDirOffsets[i])
	}

	// 2. Type directories
	nameIdx := 0
	for _, tg := range types {
		writeDirHeader(len(tg.names))
		for _, ng := range tg.names {
			_ = binary.Write(buf, binary.LittleEndian, ng.nameID)
			_ = binary.Write(buf, binary.LittleEndian, uint32(0x80000000)|nameDirOffsets[nameIdx])
			nameIdx++
		}
	}

	// 3. Name directories
	leafIdx := 0
	for _, tg := range types {
		for _, ng := range tg.names {
			writeDirHeader(len(ng.leaves))
			for _, lf := range ng.leaves {
				_ = binary.Write(buf, binary.LittleEndian, lf.langID)
				_ = binary.Write(buf, binary.LittleEndian, dataEntryStart+uint32(leafIdx*16))
				leafIdx++
			}
		}
	}

	// 4. Data entries + collect relocation offsets (each OffsetToData is at entryOffset + 0)
	relocOffsets := make([]uint32, 0, totalLeaves)
	payloadOff := payloadStart
	payloads := new(bytes.Buffer)
	for _, tg := range types {
		for _, ng := range tg.names {
			for _, lf := range ng.leaves {
				relocOffsets = append(relocOffsets, uint32(buf.Len()))
				_ = binary.Write(buf, binary.LittleEndian, payloadOff)       // OffsetToData (RVA via relocation)
				_ = binary.Write(buf, binary.LittleEndian, uint32(len(lf.data)))
				_ = binary.Write(buf, binary.LittleEndian, uint32(0)) // CodePage
				_ = binary.Write(buf, binary.LittleEndian, uint32(0)) // Reserved

				payloads.Write(lf.data)
				pad4(payloads)
				payloadOff = payloadStart + uint32(payloads.Len())
			}
		}
	}
	pad4(buf)
	buf.Write(payloads.Bytes())
	return buf.Bytes(), relocOffsets
}

func buildCOFF(rsrcData []byte, relocOffsets []uint32) []byte {
	// Layout:
	// - COFF File Header (20 bytes)
	// - Section Header ".rsrc" (40 bytes)
	// - Raw .rsrc section data
	// - Relocations (10 bytes each)
	// - Symbol Table (1 symbol = 18 bytes, pointing to .rsrc section)
	// - String Table (4 bytes, empty)
	const (
		fileHdrSize    = 20
		secHdrSize     = 40
		relocEntrySize = 10
		symEntrySize   = 18
	)
	rawDataPtr := uint32(fileHdrSize + secHdrSize)
	relocPtr := rawDataPtr + uint32(len(rsrcData))
	symTabPtr := relocPtr + uint32(len(relocOffsets)*relocEntrySize)

	buf := new(bytes.Buffer)
	// COFF File Header (IMAGE_FILE_MACHINE_AMD64 = 0x8664)
	_ = binary.Write(buf, binary.LittleEndian, uint16(0x8664)) // Machine
	_ = binary.Write(buf, binary.LittleEndian, uint16(1))      // NumberOfSections
	_ = binary.Write(buf, binary.LittleEndian, uint32(0))      // TimeDateStamp
	_ = binary.Write(buf, binary.LittleEndian, symTabPtr)      // PointerToSymbolTable
	_ = binary.Write(buf, binary.LittleEndian, uint32(1))      // NumberOfSymbols
	_ = binary.Write(buf, binary.LittleEndian, uint16(0))      // SizeOfOptionalHeader
	_ = binary.Write(buf, binary.LittleEndian, uint16(0x0104)) // Characteristics (32BIT/LINE_NUMS_STRIPPED harmless; 0x0000 also valid)

	// Section Header ".rsrc\0\0\0"
	buf.Write([]byte{'.', 'r', 's', 'r', 'c', 0, 0, 0})
	_ = binary.Write(buf, binary.LittleEndian, uint32(0))                    // VirtualSize
	_ = binary.Write(buf, binary.LittleEndian, uint32(0))                    // VirtualAddress
	_ = binary.Write(buf, binary.LittleEndian, uint32(len(rsrcData)))        // SizeOfRawData
	_ = binary.Write(buf, binary.LittleEndian, rawDataPtr)                   // PointerToRawData
	_ = binary.Write(buf, binary.LittleEndian, relocPtr)                     // PointerToRelocations
	_ = binary.Write(buf, binary.LittleEndian, uint32(0))                    // PointerToLinenumbers
	_ = binary.Write(buf, binary.LittleEndian, uint16(len(relocOffsets)))    // NumberOfRelocations
	_ = binary.Write(buf, binary.LittleEndian, uint16(0))                    // NumberOfLinenumbers
	_ = binary.Write(buf, binary.LittleEndian, uint32(0x40000040))           // IMAGE_SCN_CNT_INITIALIZED_DATA | IMAGE_SCN_MEM_READ

	// Section raw data
	buf.Write(rsrcData)

	// Relocations: IMAGE_REL_AMD64_ADDR32NB (type 3) against symbol index 0 (.rsrc)
	for _, off := range relocOffsets {
		_ = binary.Write(buf, binary.LittleEndian, off)
		_ = binary.Write(buf, binary.LittleEndian, uint32(0)) // SymbolTableIndex = 0
		_ = binary.Write(buf, binary.LittleEndian, uint16(3)) // IMAGE_REL_AMD64_ADDR32NB
	}

	// Symbol 0: ".rsrc" section symbol
	buf.Write([]byte{'.', 'r', 's', 'r', 'c', 0, 0, 0})
	_ = binary.Write(buf, binary.LittleEndian, uint32(0)) // Value
	_ = binary.Write(buf, binary.LittleEndian, int16(1))  // SectionNumber (1-based)
	_ = binary.Write(buf, binary.LittleEndian, uint16(0)) // Type
	buf.WriteByte(3)                                      // IMAGE_SYM_CLASS_STATIC
	buf.WriteByte(0)                                      // NumberOfAuxSymbols

	// String table (minimum 4 bytes = length 4)
	_ = binary.Write(buf, binary.LittleEndian, uint32(4))
	return buf.Bytes()
}

func main() {
	icoPath := flag.String("ico", "", "path to input .ico file")
	version := flag.String("version", "0.0.0-dev", "application version string")
	productName := flag.String("product", "OmniForge", "product name")
	fileDesc := flag.String("description", "Android firmware unpack, edit, preflight and repack workbench", "file description")
	outPath := flag.String("out", "rsrc_windows_amd64.syso", "output .syso path")
	flag.Parse()

	if strings.TrimSpace(*icoPath) == "" {
		fmt.Fprintln(os.Stderr, "gen_winres: -ico is required")
		os.Exit(2)
	}
	icoRaw, err := os.ReadFile(*icoPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gen_winres: read ico: %v\n", err)
		os.Exit(1)
	}
	images, err := parseICO(icoRaw)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gen_winres: parse ico: %v\n", err)
		os.Exit(1)
	}

	var leaves []resLeaf
	// RT_ICON = 3
	for i, img := range images {
		leaves = append(leaves, resLeaf{
			typeID: 3,
			nameID: uint32(i + 1),
			langID: 0x0409,
			data:   img.data,
		})
	}
	// RT_GROUP_ICON = 14
	leaves = append(leaves, resLeaf{
		typeID: 14,
		nameID: 1,
		langID: 0x0409,
		data:   buildGroupIconData(images),
	})
	// RT_VERSION = 16
	leaves = append(leaves, resLeaf{
		typeID: 16,
		nameID: 1,
		langID: 0x0409,
		data:   buildVersionInfoData(*version, *productName, *fileDesc),
	})
	// RT_MANIFEST = 24 (enables Windows 10/11 longPathAware >260 chars & PerMonitorV2 DPI scaling)
	leaves = append(leaves, resLeaf{
		typeID: 24,
		nameID: 1,
		langID: 0x0409,
		data:   buildAppManifestXML(*version, *productName),
	})

	rsrcData, relocs := buildRsrcSection(leaves)
	coff := buildCOFF(rsrcData, relocs)
	if err := os.WriteFile(*outPath, coff, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "gen_winres: write syso: %v\n", err)
		os.Exit(1)
	}
}
