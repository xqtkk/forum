// Package qr draws QR codes (byte mode, error correction level M,
// versions 1–10, up to 213 bytes) with the standard library only. It is
// enough for otpauth:// links that authenticator apps scan.
package qr

import (
	"errors"
	"fmt"
	"strings"
)

// ErrTooLong is returned for text longer than version 10 can hold.
var ErrTooLong = errors.New("qr: text is too long")

type blockSpec struct{ ecPerBlock, blocks1, data1, blocks2, data2 int }

// Error correction level M block structure for versions 1–10.
var specs = [...]blockSpec{
	{10, 1, 16, 0, 0}, {16, 1, 28, 0, 0}, {26, 1, 44, 0, 0}, {18, 2, 32, 0, 0}, {24, 2, 43, 0, 0},
	{16, 4, 27, 0, 0}, {18, 4, 31, 0, 0}, {22, 2, 38, 2, 39}, {22, 3, 36, 2, 37}, {26, 4, 43, 1, 44},
}

var alignment = [...][]int{nil, {6, 18}, {6, 22}, {6, 26}, {6, 30}, {6, 34}, {6, 22, 38}, {6, 24, 42}, {6, 26, 46}, {6, 28, 50}}

func (s blockSpec) dataCodewords() int { return s.blocks1*s.data1 + s.blocks2*s.data2 }

// Code is a drawn QR code; Dark(x, y) tells whether a module is dark.
type Code struct {
	Size    int
	modules [][]bool
	isFunc  [][]bool
}

// Dark reports whether the module in column x, row y is dark.
func (c *Code) Dark(x, y int) bool { return c.modules[y][x] }

// Encode makes the smallest QR code that holds text.
func Encode(text string) (*Code, error) {
	data := []byte(text)
	version := 0
	for v := 1; v <= len(specs); v++ {
		countBits := 8
		if v >= 10 {
			countBits = 16
		}
		if 4+countBits+8*len(data) <= specs[v-1].dataCodewords()*8 {
			version = v
			break
		}
	}
	if version == 0 {
		return nil, ErrTooLong
	}
	spec := specs[version-1]
	codewords := addErrorCorrection(dataCodewords(data, version, spec), spec)
	size := version*4 + 17
	c := &Code{Size: size, modules: grid(size), isFunc: grid(size)}
	c.drawFunctionPatterns(version)
	c.drawCodewords(codewords)
	best, bestPenalty := 0, -1
	for mask := 0; mask < 8; mask++ {
		c.applyMask(mask)
		c.drawFormat(mask)
		if p := c.penalty(); bestPenalty < 0 || p < bestPenalty {
			best, bestPenalty = mask, p
		}
		c.applyMask(mask) // XOR again undoes it
	}
	c.applyMask(best)
	c.drawFormat(best)
	return c, nil
}

func grid(size int) [][]bool {
	g := make([][]bool, size)
	for i := range g {
		g[i] = make([]bool, size)
	}
	return g
}

func dataCodewords(data []byte, version int, spec blockSpec) []byte {
	var bits []bool
	put := func(value, length int) {
		for i := length - 1; i >= 0; i-- {
			bits = append(bits, (value>>i)&1 == 1)
		}
	}
	countBits := 8
	if version >= 10 {
		countBits = 16
	}
	put(0b0100, 4)
	put(len(data), countBits)
	for _, b := range data {
		put(int(b), 8)
	}
	capacity := spec.dataCodewords() * 8
	for i := 0; i < 4 && len(bits) < capacity; i++ {
		bits = append(bits, false)
	}
	for len(bits)%8 != 0 {
		bits = append(bits, false)
	}
	out := make([]byte, 0, spec.dataCodewords())
	for i := 0; i < len(bits); i += 8 {
		var b byte
		for j := 0; j < 8; j++ {
			if bits[i+j] {
				b |= 1 << (7 - j)
			}
		}
		out = append(out, b)
	}
	for pad := byte(0xEC); len(out) < spec.dataCodewords(); pad ^= 0xEC ^ 0x11 {
		out = append(out, pad)
	}
	return out
}

func addErrorCorrection(data []byte, spec blockSpec) []byte {
	divisor := rsDivisor(spec.ecPerBlock)
	var blocks, ecBlocks [][]byte
	offset := 0
	for i := 0; i < spec.blocks1+spec.blocks2; i++ {
		length := spec.data1
		if i >= spec.blocks1 {
			length = spec.data2
		}
		block := data[offset : offset+length]
		offset += length
		blocks = append(blocks, block)
		ecBlocks = append(ecBlocks, rsRemainder(block, divisor))
	}
	var out []byte
	for i := 0; i < spec.data2 || i < spec.data1; i++ {
		for _, b := range blocks {
			if i < len(b) {
				out = append(out, b[i])
			}
		}
	}
	for i := 0; i < spec.ecPerBlock; i++ {
		for _, b := range ecBlocks {
			out = append(out, b[i])
		}
	}
	return out
}

func gfMul(x, y byte) byte {
	var z int
	for i := 7; i >= 0; i-- {
		z = (z << 1) ^ ((z >> 7) * 0x11D)
		z ^= int((y>>i)&1) * int(x)
	}
	return byte(z)
}

func rsDivisor(degree int) []byte {
	result := make([]byte, degree)
	result[degree-1] = 1
	root := byte(1)
	for i := 0; i < degree; i++ {
		for j := range result {
			result[j] = gfMul(result[j], root)
			if j+1 < len(result) {
				result[j] ^= result[j+1]
			}
		}
		root = gfMul(root, 2)
	}
	return result
}

func rsRemainder(data, divisor []byte) []byte {
	result := make([]byte, len(divisor))
	for _, b := range data {
		factor := b ^ result[0]
		copy(result, result[1:])
		result[len(result)-1] = 0
		for i, coef := range divisor {
			result[i] ^= gfMul(coef, factor)
		}
	}
	return result
}

func (c *Code) set(x, y int, dark bool) {
	c.modules[y][x] = dark
	c.isFunc[y][x] = true
}

func (c *Code) drawFunctionPatterns(version int) {
	size := c.Size
	for i := 0; i < size; i++ {
		c.set(6, i, i%2 == 0)
		c.set(i, 6, i%2 == 0)
	}
	for _, center := range [][2]int{{3, 3}, {size - 4, 3}, {3, size - 4}} {
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				x, y := center[0]+dx, center[1]+dy
				if x < 0 || y < 0 || x >= size || y >= size {
					continue
				}
				d := max(abs(dx), abs(dy))
				c.set(x, y, d != 2 && d != 4)
			}
		}
	}
	pos := alignment[version-1]
	last := len(pos) - 1
	for i, py := range pos {
		for j, px := range pos {
			if (i == 0 && j == 0) || (i == 0 && j == last) || (i == last && j == 0) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					c.set(px+dx, py+dy, max(abs(dx), abs(dy)) != 1)
				}
			}
		}
	}
	c.drawFormat(0) // reserves the format areas; the real bits come later
	if version >= 7 {
		rem := version
		for i := 0; i < 12; i++ {
			rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
		}
		bits := version<<12 | rem
		for i := 0; i < 18; i++ {
			dark := (bits>>i)&1 == 1
			a, b := size-11+i%3, i/3
			c.set(a, b, dark)
			c.set(b, a, dark)
		}
	}
}

func (c *Code) drawFormat(mask int) {
	data := 0b00<<3 | mask // level M
	rem := data
	for i := 0; i < 10; i++ {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	bits := (data<<10 | rem) ^ 0x5412
	bit := func(i int) bool { return (bits>>i)&1 == 1 }
	size := c.Size
	for i := 0; i <= 5; i++ {
		c.set(8, i, bit(i))
	}
	c.set(8, 7, bit(6))
	c.set(8, 8, bit(7))
	c.set(7, 8, bit(8))
	for i := 9; i < 15; i++ {
		c.set(14-i, 8, bit(i))
	}
	for i := 0; i < 8; i++ {
		c.set(size-1-i, 8, bit(i))
	}
	for i := 8; i < 15; i++ {
		c.set(8, size-15+i, bit(i))
	}
	c.set(8, size-8, true)
}

func (c *Code) drawCodewords(data []byte) {
	i := 0
	size := c.Size
	for right := size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < size; vert++ {
			for j := 0; j < 2; j++ {
				x := right - j
				y := vert
				if (right+1)&2 == 0 {
					y = size - 1 - vert
				}
				if !c.isFunc[y][x] && i < len(data)*8 {
					c.modules[y][x] = (data[i>>3]>>(7-(i&7)))&1 == 1
					i++
				}
			}
		}
	}
}

func (c *Code) applyMask(mask int) {
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.isFunc[y][x] {
				continue
			}
			var invert bool
			switch mask {
			case 0:
				invert = (x+y)%2 == 0
			case 1:
				invert = y%2 == 0
			case 2:
				invert = x%3 == 0
			case 3:
				invert = (x+y)%3 == 0
			case 4:
				invert = (x/3+y/2)%2 == 0
			case 5:
				invert = x*y%2+x*y%3 == 0
			case 6:
				invert = (x*y%2+x*y%3)%2 == 0
			default:
				invert = ((x+y)%2+x*y%3)%2 == 0
			}
			if invert {
				c.modules[y][x] = !c.modules[y][x]
			}
		}
	}
}

// penalty scores how hard a masked code is to read; lower is better.
func (c *Code) penalty() int {
	size, score := c.Size, 0
	line := func(get func(int) bool) {
		run := 1
		for i := 1; i <= size; i++ {
			if i < size && get(i) == get(i-1) {
				run++
				continue
			}
			if run >= 5 {
				score += 3 + run - 5
			}
			run = 1
		}
		pattern := []bool{true, false, true, true, true, false, true}
		for i := 0; i+7 <= size; i++ {
			match := true
			for k, want := range pattern {
				if get(i+k) != want {
					match = false
					break
				}
			}
			if !match {
				continue
			}
			lightBefore, lightAfter := true, true
			for k := 1; k <= 4; k++ {
				if i-k >= 0 && get(i-k) {
					lightBefore = false
				}
				if i+6+k < size && get(i+6+k) {
					lightAfter = false
				}
			}
			if lightBefore || lightAfter {
				score += 40
			}
		}
	}
	dark := 0
	for y := 0; y < size; y++ {
		line(func(x int) bool { return c.modules[y][x] })
		line(func(x int) bool { return c.modules[x][y] })
		for x := 0; x < size; x++ {
			if c.modules[y][x] {
				dark++
			}
			if x+1 < size && y+1 < size {
				v := c.modules[y][x]
				if c.modules[y][x+1] == v && c.modules[y+1][x] == v && c.modules[y+1][x+1] == v {
					score += 3
				}
			}
		}
	}
	total := size * size
	k := (abs(dark*20-total*10) + total - 1) / total
	return score + (k-1)*10
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// SVG draws the code with a four-module quiet zone as an SVG document that
// scales to its container.
func (c *Code) SVG(label string) string {
	var b strings.Builder
	n := c.Size + 8
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges" role="img" aria-label="%s"><rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="`, n, n, escape(label), n, n)
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.modules[y][x] {
				fmt.Fprintf(&b, "M%d %dh1v1h-1z", x+4, y+4)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String()
}

func escape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}
