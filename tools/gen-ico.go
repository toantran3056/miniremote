//go:build ignore

// Generates installer/miniremote.ico (16, 32, 48, 256 px PNG-in-ICO frames) from web/public/icons/icon-512.png.
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
)

func main() {
	srcPath := "web/public/icons/icon-512.png"
	dstPath := "installer/miniremote.ico"
	if len(os.Args) >= 3 {
		srcPath = os.Args[1]
		dstPath = os.Args[2]
	}

	f, err := os.Open(srcPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open %s: %v\n", srcPath, err)
		os.Exit(1)
	}
	defer f.Close()

	srcImg, err := png.Decode(f)
	if err != nil {
		fmt.Fprintf(os.Stderr, "decode png: %v\n", err)
		os.Exit(1)
	}

	sizes := []int{16, 32, 48, 256}
	frames := make([][]byte, len(sizes))
	for i, sz := range sizes {
		resized := resizeBox(srcImg, sz, sz)
		var buf bytes.Buffer
		if err := png.Encode(&buf, resized); err != nil {
			fmt.Fprintf(os.Stderr, "encode %d: %v\n", sz, err)
			os.Exit(1)
		}
		frames[i] = buf.Bytes()
	}

	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "mkdir: %v\n", err)
		os.Exit(1)
	}

	var out bytes.Buffer
	// ICONDIR header: reserved=0, type=1 (ICO), count=len(sizes)
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))
	_ = binary.Write(&out, binary.LittleEndian, uint16(1))
	_ = binary.Write(&out, binary.LittleEndian, uint16(len(sizes)))

	offset := uint32(6 + 16*len(sizes))
	for i, sz := range sizes {
		w := byte(sz)
		h := byte(sz)
		if sz == 256 {
			w = 0
			h = 0
		}
		out.WriteByte(w)
		out.WriteByte(h)
		out.WriteByte(0) // color count
		out.WriteByte(0) // reserved
		_ = binary.Write(&out, binary.LittleEndian, uint16(1))              // planes
		_ = binary.Write(&out, binary.LittleEndian, uint16(32))             // bpp
		_ = binary.Write(&out, binary.LittleEndian, uint32(len(frames[i]))) // bytes in res
		_ = binary.Write(&out, binary.LittleEndian, offset)                 // image offset
		offset += uint32(len(frames[i]))
	}
	for _, fr := range frames {
		out.Write(fr)
	}

	if err := os.WriteFile(dstPath, out.Bytes(), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write %s: %v\n", dstPath, err)
		os.Exit(1)
	}
	fmt.Printf("Generated %s (%d bytes, sizes %v)\n", dstPath, out.Len(), sizes)
}

func resizeBox(src image.Image, dstW, dstH int) *image.NRGBA {
	b := src.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	for y := 0; y < dstH; y++ {
		y0 := b.Min.Y + y*srcH/dstH
		y1 := b.Min.Y + (y+1)*srcH/dstH
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < dstW; x++ {
			x0 := b.Min.X + x*srcW/dstW
			x1 := b.Min.X + (x+1)*srcW/dstW
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var rSum, gSum, bSum, aSum, count uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					c := color.NRGBAModel.Convert(src.At(sx, sy)).(color.NRGBA)
					rSum += uint64(c.R)
					gSum += uint64(c.G)
					bSum += uint64(c.B)
					aSum += uint64(c.A)
					count++
				}
			}
			dst.SetNRGBA(x, y, color.NRGBA{
				R: uint8(rSum / count),
				G: uint8(gSum / count),
				B: uint8(bSum / count),
				A: uint8(aSum / count),
			})
		}
	}
	return dst
}
