package capture

// DrawLatencyMarkerBGRA draws a 40-bit black/white block barcode (each bit is 8x8 px)
// at top-left (x=8, y=8) of a BGRA frame for glass-to-glass latency measurement (Phase 3 B6).
//
// Bit layout (MSB first, 40 bits total = 320x8 px):
//   [0..3]   sync pattern: 1, 0, 1, 0
//   [4..35]  32-bit unsigned timestamp (ms)
//   [36..39] 4-bit checksum = ((ts ^ (ts>>4) ^ (ts>>8) ^ (ts>>12) ^ (ts>>16) ^ (ts>>20) ^ (ts>>24) ^ (ts>>28)) & 0xF) ^ 0xA
func DrawLatencyMarkerBGRA(bgra []byte, w, h int, ts uint32) {
	const (
		originX   = 8
		originY   = 8
		cellSize  = 8
		totalBits = 40
	)
	if w < originX+totalBits*cellSize+4 || h < originY+cellSize+4 || len(bgra) < w*h*4 {
		return
	}

	chk := uint32(0)
	for shift := uint(0); shift < 32; shift += 4 {
		chk ^= (ts >> shift) & 0xF
	}
	chk ^= 0xA

	var bits [totalBits]uint8
	bits[0], bits[1], bits[2], bits[3] = 1, 0, 1, 0
	for i := 0; i < 32; i++ {
		bits[4+i] = uint8((ts >> (31 - i)) & 1)
	}
	for i := 0; i < 4; i++ {
		bits[36+i] = uint8((chk >> (3 - i)) & 1)
	}

	// Draw 2px dark border around the barcode to prevent video compression bleed
	bx0, by0 := originX-2, originY-2
	bx1, by1 := originX+totalBits*cellSize+2, originY+cellSize+2
	for y := by0; y < by1; y++ {
		rowOff := y * w * 4
		for x := bx0; x < bx1; x++ {
			off := rowOff + x*4
			bgra[off+0] = 0
			bgra[off+1] = 0
			bgra[off+2] = 0
			bgra[off+3] = 255
		}
	}

	for b := 0; b < totalBits; b++ {
		var val byte
		if bits[b] == 1 {
			val = 255
		}
		xStart := originX + b*cellSize
		for dy := 0; dy < cellSize; dy++ {
			rowOff := (originY + dy) * w * 4
			for dx := 0; dx < cellSize; dx++ {
				off := rowOff + (xStart+dx)*4
				bgra[off+0] = val
				bgra[off+1] = val
				bgra[off+2] = val
				bgra[off+3] = 255
			}
		}
	}
}

// DrawLatencyMarkerI420 draws the same 40-bit 8x8 px black/white barcode directly onto the Y plane
// of an I420 buffer at fixed coordinates (x=8, y=8). Drawing after scaling guarantees the Controller
// always reads the barcode at exact pixel (8, 8) regardless of source-to-target scaling.
func DrawLatencyMarkerI420(i420 []byte, w, h int, ts uint32) {
	const (
		originX   = 8
		originY   = 8
		cellSize  = 8
		totalBits = 40
	)
	if w < originX+totalBits*cellSize+4 || h < originY+cellSize+4 || len(i420) < w*h {
		return
	}

	chk := uint32(0)
	for shift := uint(0); shift < 32; shift += 4 {
		chk ^= (ts >> shift) & 0xF
	}
	chk ^= 0xA

	var bits [totalBits]uint8
	bits[0], bits[1], bits[2], bits[3] = 1, 0, 1, 0
	for i := 0; i < 32; i++ {
		bits[4+i] = uint8((ts >> (31 - i)) & 1)
	}
	for i := 0; i < 4; i++ {
		bits[36+i] = uint8((chk >> (3 - i)) & 1)
	}

	// 2px dark border (Y=16)
	for y := originY - 2; y < originY+cellSize+2; y++ {
		row := y * w
		for x := originX - 2; x < originX+totalBits*cellSize+2; x++ {
			i420[row+x] = 16
		}
	}

	for b := 0; b < totalBits; b++ {
		yVal := byte(16)
		if bits[b] == 1 {
			yVal = 235
		}
		xStart := originX + b*cellSize
		for dy := 0; dy < cellSize; dy++ {
			row := (originY + dy) * w
			for dx := 0; dx < cellSize; dx++ {
				i420[row+xStart+dx] = yVal
			}
		}
	}
}
