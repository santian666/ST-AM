package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

// 纯 Go 生成抗锯齿多尺寸 icon.ico、icon.png、tray.png 以及 Windows PE 资源文件 rsrc_windows_amd64.syso
func main() {
	if err := os.MkdirAll("assets", 0o755); err != nil {
		panic(err)
	}

	sizes := []int{16, 32, 48, 64, 128, 256}
	pngList := make([][]byte, len(sizes))
	for i, sz := range sizes {
		img := renderBrandIcon(sz)
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			panic(err)
		}
		pngList[i] = buf.Bytes()
		if sz == 32 {
			if err := os.WriteFile(filepath.Join("assets", "tray.png"), pngList[i], 0o644); err != nil {
				panic(err)
			}
		}
		if sz == 128 {
			if err := os.WriteFile(filepath.Join("assets", "icon.png"), pngList[i], 0o644); err != nil {
				panic(err)
			}
		}
	}

	icoBytes := buildICO(sizes, pngList)
	if err := os.WriteFile(filepath.Join("assets", "icon.ico"), icoBytes, 0o644); err != nil {
		panic(err)
	}

	sysoBytes := buildWin64Syso(sizes, pngList)
	if err := os.WriteFile("rsrc_windows_amd64.syso", sysoBytes, 0o644); err != nil {
		panic(err)
	}
	fmt.Println("已生成 assets/icon.ico、assets/icon.png、assets/tray.png 与 rsrc_windows_amd64.syso")
}

// 4x MSAA 超采样绘制 FYMuse 专属品牌图标（圆角深蓝科技盾底 + 立体 M 字环境标识 + 独立绿点）
func renderBrandIcon(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	const samples = 4
	fSize := float64(size)

	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			var rSum, gSum, bSum, aSum float64
			for sy := 0; sy < samples; sy++ {
				for sx := 0; sx < samples; sx++ {
					u := (float64(px) + (float64(sx)+0.5)/samples) / fSize * 256.0
					v := (float64(py) + (float64(sy)+0.5)/samples) / fSize * 256.0
					cr, cg, cb, ca := sampleLogo(u, v)
					alpha := float64(ca) / 255.0
					rSum += float64(cr) * alpha
					gSum += float64(cg) * alpha
					bSum += float64(cb) * alpha
					aSum += alpha
				}
			}
			const total = samples * samples
			aAvg := aSum / total
			if aAvg <= 0.001 {
				img.SetNRGBA(px, py, color.NRGBA{0, 0, 0, 0})
				continue
			}
			img.SetNRGBA(px, py, color.NRGBA{
				R: clampByte((rSum / total) / aAvg),
				G: clampByte((gSum / total) / aAvg),
				B: clampByte((bSum / total) / aAvg),
				A: clampByte(aAvg * 255.0),
			})
		}
	}
	return img
}

func sampleLogo(x, y float64) (uint8, uint8, uint8, uint8) {
	// 圆角矩形主体: [16, 240], rx = 52
	if !inRoundedRect(x, y, 16, 16, 224, 224, 52) {
		return 0, 0, 0, 0
	}
	// 对角科技蓝渐变
	t := math.Max(0, math.Min(1, ((x-16)+(y-16))/448.0))
	var br, bg, bb float64
	if t < 0.55 {
		k := t / 0.55
		br = lerp(30, 37, k)
		bg = lerp(58, 99, k)
		bb = lerp(138, 235, k)
	} else {
		k := (t - 0.55) / 0.45
		br = lerp(37, 14, k)
		bg = lerp(99, 165, k)
		bb = lerp(235, 233, k)
	}

	// 内部隔离护盾暗纹
	if inShield(x, y) {
		br = lerp(br, 15, 0.24)
		bg = lerp(bg, 23, 0.24)
		bb = lerp(bb, 42, 0.24)
	}

	// 右上角独立环境在线绿点 (cx=190, cy=66, r=15)
	distDot := math.Hypot(x-190, y-66)
	if distDot <= 18.5 {
		if distDot <= 14.0 {
			return 34, 197, 94, 255
		}
		// 白色微描边环
		return 240, 253, 244, 255
	}

	// 核心 ST 标志路径
	if inLettersST(x, y) {
		wy := math.Max(0, math.Min(1, (y-86)/90.0))
		mr := lerp(255, 224, wy)
		mg := lerp(255, 242, wy)
		mb := lerp(255, 254, wy)
		return clampByte(mr), clampByte(mg), clampByte(mb), 255
	}

	return clampByte(br), clampByte(bg), clampByte(bb), 255
}

func inRoundedRect(x, y, rx, ry, rw, rh, rad float64) bool {
	if x < rx || x > rx+rw || y < ry || y > ry+rh {
		return false
	}
	cx := math.Max(rx+rad, math.Min(rx+rw-rad, x))
	cy := math.Max(ry+rad, math.Min(ry+rh-rad, y))
	return math.Hypot(x-cx, y-cy) <= rad
}

func inShield(x, y float64) bool {
	if y < 48 || y > 214 {
		return false
	}
	dx := math.Abs(x - 128)
	if y <= 76 {
		maxW := (y - 48) / (76 - 48) * 66
		return dx <= maxW
	}
	if y <= 132 {
		return dx <= 66
	}
	k := (y - 132) / (214 - 132)
	maxW := 66 * (1 - k*k*0.88)
	return dx <= maxW
}

func distToSegment(px, py, ax, ay, bx, by float64) float64 {
	vx, vy := bx-ax, by-ay
	wx, wy := px-ax, py-ay
	c1 := wx*vx + wy*vy
	if c1 <= 0 {
		return math.Hypot(px-ax, py-ay)
	}
	c2 := vx*vx + vy*vy
	if c2 <= c1 {
		return math.Hypot(px-bx, py-by)
	}
	b := c1 / c2
	return math.Hypot(px-(ax+b*vx), py-(ay+b*vy))
}

func inLettersST(x, y float64) bool {
	const r = 9.0
	// 字母 S 几何折线圆角笔触
	sPts := [][2]float64{
		{116, 96}, {78, 96}, {68, 106}, {68, 118}, {78, 128},
		{106, 128}, {116, 138}, {116, 154}, {106, 164}, {68, 164},
	}
	for i := 0; i < len(sPts)-1; i++ {
		if distToSegment(x, y, sPts[i][0], sPts[i][1], sPts[i+1][0], sPts[i+1][1]) <= r {
			return true
		}
	}
	// 字母 T 横梁与中柱
	if distToSegment(x, y, 138, 96, 192, 96) <= r {
		return true
	}
	if distToSegment(x, y, 165, 96, 165, 164) <= r {
		return true
	}
	return false
}

func lerp(a, b, t float64) float64 { return a + (b-a)*t }

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}

func buildICO(sizes []int, pngs [][]byte) []byte {
	var hdr bytes.Buffer
	_ = binary.Write(&hdr, binary.LittleEndian, uint16(0))
	_ = binary.Write(&hdr, binary.LittleEndian, uint16(1))
	_ = binary.Write(&hdr, binary.LittleEndian, uint16(len(sizes)))

	offset := uint32(6 + 16*len(sizes))
	for i, sz := range sizes {
		w := uint8(sz)
		if sz >= 256 {
			w = 0
		}
		hdr.WriteByte(w)
		hdr.WriteByte(w)
		hdr.WriteByte(0)
		hdr.WriteByte(0)
		_ = binary.Write(&hdr, binary.LittleEndian, uint16(1))
		_ = binary.Write(&hdr, binary.LittleEndian, uint16(32))
		_ = binary.Write(&hdr, binary.LittleEndian, uint32(len(pngs[i])))
		_ = binary.Write(&hdr, binary.LittleEndian, offset)
		offset += uint32(len(pngs[i]))
	}
	for _, p := range pngs {
		hdr.Write(p)
	}
	return hdr.Bytes()
}

// 生成标准 x86_64 COFF .rsrc 目标文件，嵌入 RT_ICON (3)、RT_GROUP_ICON (14) 与 RT_MANIFEST (24)
func buildWin64Syso(sizes []int, pngs [][]byte) []byte {
	manifest := []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0" xmlns:asmv3="urn:schemas-microsoft-com:asm.v3">
  <assemblyIdentity type="win32" name="STMultiAccount.App" version="0.0.5.0" processorArchitecture="amd64"/>
  <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3">
    <security>
      <requestedPrivileges>
        <requestedExecutionLevel level="asInvoker" uiAccess="false"/>
      </requestedPrivileges>
    </security>
  </trustInfo>
  <dependency>
    <dependentAssembly>
      <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
    </dependentAssembly>
  </dependency>
  <asmv3:application>
    <asmv3:windowsSettings>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2, PerMonitor</dpiAwareness>
    </asmv3:windowsSettings>
  </asmv3:application>
</assembly>`)

	// 构建 GRPICONDIR (RT_GROUP_ICON, ID=1)
	var grp bytes.Buffer
	_ = binary.Write(&grp, binary.LittleEndian, uint16(0))
	_ = binary.Write(&grp, binary.LittleEndian, uint16(1))
	_ = binary.Write(&grp, binary.LittleEndian, uint16(len(sizes)))
	for i, sz := range sizes {
		w := uint8(sz)
		if sz >= 256 {
			w = 0
		}
		grp.WriteByte(w)
		grp.WriteByte(w)
		grp.WriteByte(0)
		grp.WriteByte(0)
		_ = binary.Write(&grp, binary.LittleEndian, uint16(1))
		_ = binary.Write(&grp, binary.LittleEndian, uint16(32))
		_ = binary.Write(&grp, binary.LittleEndian, uint32(len(pngs[i])))
		_ = binary.Write(&grp, binary.LittleEndian, uint16(i+1))
	}
	grpBytes := grp.Bytes()

	type resBlob struct {
		typeID uint16
		nameID uint16
		data   []byte
	}
	var blobs []resBlob
	for i, p := range pngs {
		blobs = append(blobs, resBlob{typeID: 3, nameID: uint16(i + 1), data: p})
	}
	blobs = append(blobs, resBlob{typeID: 14, nameID: 1, data: grpBytes})
	blobs = append(blobs, resBlob{typeID: 24, nameID: 1, data: manifest})

	// 三级资源目录树: Root (3 types: 3, 14, 24) -> Name dirs -> Lang dirs (0x0409) -> Data entries
	nIcons := len(pngs)
	// 目录大小计算:
	// Root dir: 16 + 3*8 = 40
	// Type 3 Name dir: 16 + nIcons*8
	// Type 14 Name dir: 16 + 1*8 = 24
	// Type 24 Name dir: 16 + 1*8 = 24
	// Lang dirs: (nIcons + 2) * (16 + 1*8) = (nIcons + 2) * 24
	// Data entries: (nIcons + 2) * 16
	totalItems := nIcons + 2
	offRoot := uint32(0)
	offType3 := offRoot + 40
	offType14 := offType3 + uint32(16+nIcons*8)
	offType24 := offType14 + 24
	offLangBase := offType24 + 24
	offDataEntries := offLangBase + uint32(totalItems*24)
	offPayloads := align8(offDataEntries + uint32(totalItems*16))

	var rsrc bytes.Buffer
	writeDirHeader := func(idEntries uint16) {
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0))
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0))
		_ = binary.Write(&rsrc, binary.LittleEndian, uint16(0))
		_ = binary.Write(&rsrc, binary.LittleEndian, uint16(0))
		_ = binary.Write(&rsrc, binary.LittleEndian, uint16(0))
		_ = binary.Write(&rsrc, binary.LittleEndian, idEntries)
	}
	writeDirEntry := func(id uint16, target uint32, isSubdir bool) {
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(id))
		if isSubdir {
			target |= 0x80000000
		}
		_ = binary.Write(&rsrc, binary.LittleEndian, target)
	}

	// 1. Root dir
	writeDirHeader(3)
	writeDirEntry(3, offType3, true)
	writeDirEntry(14, offType14, true)
	writeDirEntry(24, offType24, true)

	// 2. Type 3 Name dir
	writeDirHeader(uint16(nIcons))
	for i := 0; i < nIcons; i++ {
		writeDirEntry(uint16(i+1), offLangBase+uint32(i*24), true)
	}
	// Type 14 Name dir
	writeDirHeader(1)
	writeDirEntry(1, offLangBase+uint32(nIcons*24), true)
	// Type 24 Name dir
	writeDirHeader(1)
	writeDirEntry(1, offLangBase+uint32((nIcons+1)*24), true)

	// 3. Lang dirs
	for i := 0; i < totalItems; i++ {
		writeDirHeader(1)
		writeDirEntry(0x0409, offDataEntries+uint32(i*16), false)
	}

	// 4. Data entries & relocation tracking
	dataOffsets := make([]uint32, totalItems)
	relocAddrs := make([]uint32, totalItems)
	curPayload := offPayloads
	for i, b := range blobs {
		dataOffsets[i] = curPayload
		relocAddrs[i] = offDataEntries + uint32(i*16)
		_ = binary.Write(&rsrc, binary.LittleEndian, curPayload) // RVA placeholder (relocated from .rsrc symbol)
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(len(b.data)))
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0))
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0))
		curPayload = align8(curPayload + uint32(len(b.data)))
	}

	for uint32(rsrc.Len()) < offPayloads {
		rsrc.WriteByte(0)
	}
	for i, b := range blobs {
		for uint32(rsrc.Len()) < dataOffsets[i] {
			rsrc.WriteByte(0)
		}
		rsrc.Write(b.data)
	}
	for uint32(rsrc.Len()) < curPayload {
		rsrc.WriteByte(0)
	}
	secData := rsrc.Bytes()

	// 组装 COFF Object (Machine = IMAGE_FILE_MACHINE_AMD64 = 0x8664)
	const (
		coffHdrSize = 20
		secHdrSize  = 40
		relocSize   = 10
		symSize     = 18
	)
	offSecData := uint32(coffHdrSize + secHdrSize)
	offRelocs := offSecData + uint32(len(secData))
	offSyms := offRelocs + uint32(totalItems*relocSize)

	var out bytes.Buffer
	// COFF File Header
	_ = binary.Write(&out, binary.LittleEndian, uint16(0x8664))        // Machine: AMD64
	_ = binary.Write(&out, binary.LittleEndian, uint16(1))             // NumberOfSections
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))             // TimeDateStamp
	_ = binary.Write(&out, binary.LittleEndian, offSyms)               // PointerToSymbolTable
	_ = binary.Write(&out, binary.LittleEndian, uint32(1))             // NumberOfSymbols
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))             // SizeOfOptionalHeader
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))             // Characteristics

	// Section Header: .rsrc
	var secName [8]byte
	copy(secName[:], ".rsrc")
	out.Write(secName[:])
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))             // VirtualSize
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))             // VirtualAddress
	_ = binary.Write(&out, binary.LittleEndian, uint32(len(secData)))  // SizeOfRawData
	_ = binary.Write(&out, binary.LittleEndian, offSecData)            // PointerToRawData
	_ = binary.Write(&out, binary.LittleEndian, offRelocs)             // PointerToRelocations
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))             // PointerToLinenumbers
	_ = binary.Write(&out, binary.LittleEndian, uint16(totalItems))    // NumberOfRelocations
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))             // NumberOfLinenumbers
	_ = binary.Write(&out, binary.LittleEndian, uint32(0x40000040))    // IMAGE_SCN_CNT_INITIALIZED_DATA | IMAGE_SCN_MEM_READ

	// Section Raw Data
	out.Write(secData)

	// Relocations: IMAGE_REL_AMD64_ADDR32NB = 0x0003 against symbol 0 (.rsrc)
	for _, rvaAddr := range relocAddrs {
		_ = binary.Write(&out, binary.LittleEndian, rvaAddr)
		_ = binary.Write(&out, binary.LittleEndian, uint32(0))
		_ = binary.Write(&out, binary.LittleEndian, uint16(0x0003))
	}

	// Symbol 0: .rsrc
	out.Write(secName[:])
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))  // Value
	_ = binary.Write(&out, binary.LittleEndian, int16(1))   // SectionNumber = 1
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))  // Type
	out.WriteByte(3)                                        // StorageClass = IMAGE_SYM_CLASS_STATIC
	out.WriteByte(0)                                        // NumberOfAuxSymbols

	// String table (empty: size = 4)
	_ = binary.Write(&out, binary.LittleEndian, uint32(4))
	return out.Bytes()
}

func align8(v uint32) uint32 {
	return (v + 7) &^ 7
}
