// Package qr draws QR codes (ISO/IEC 18004) for the set-up of an authenticator
// app: bytes, medium error correction, versions 1 to 15. It is small enough to
// read and keeps a secret away from foreign code and foreign servers.
package qr

import "errors"

// Rows returns the picture as rows of 0 and 1, without the quiet zone.
func Rows(text string) ([]string, error) {
	m, err := encode([]byte(text))
	if err != nil {
		return nil, err
	}
	out := make([]string, len(m))
	for y, r := range m {
		b := make([]byte, len(r))
		for x, dark := range r {
			b[x] = '0'
			if dark {
				b[x] = '1'
			}
		}
		out[y] = string(b)
	}
	return out, nil
}

// blocks of level M: check bytes per block, blocks and data bytes of group 1,
// blocks of group 2 (which hold one byte more).
var blocks = [16][4]int{{}, {10, 1, 16, 0}, {16, 1, 28, 0}, {26, 1, 44, 0}, {18, 2, 32, 0}, {24, 2, 43, 0}, {16, 4, 27, 0}, {18, 4, 31, 0},
	{22, 2, 38, 2}, {22, 3, 36, 2}, {26, 4, 43, 1}, {30, 1, 50, 4}, {22, 6, 36, 2}, {22, 8, 37, 1}, {24, 4, 40, 5}, {24, 5, 41, 5}}

var align = [16][]int{nil, nil, {6, 18}, {6, 22}, {6, 26}, {6, 30}, {6, 34}, {6, 22, 38}, {6, 24, 42}, {6, 26, 46}, {6, 28, 50}, {6, 30, 54}, {6, 32, 58}, {6, 34, 62}, {6, 26, 46, 66}, {6, 26, 48, 70}}

var exp, log [256]byte

func init() {
	x := 1
	for i := range 255 {
		exp[i], log[x] = byte(x), byte(i)
		if x <<= 1; x > 255 {
			x ^= 0x11d
		}
	}
	exp[255] = exp[0]
}

func mul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return exp[(int(log[a])+int(log[b]))%255]
}

// check is the remainder of the Reed-Solomon division.
func check(data []byte, n int) []byte {
	gen := make([]byte, n) // without the leading 1
	gen[n-1] = 1
	for i := range n {
		for j := range n {
			gen[j] = mul(gen[j], exp[i])
			if j+1 < n {
				gen[j] ^= gen[j+1]
			}
		}
	}
	rem := make([]byte, n)
	for _, d := range data {
		f := d ^ rem[0]
		copy(rem, rem[1:])
		rem[n-1] = 0
		for j := range n {
			rem[j] ^= mul(gen[j], f)
		}
	}
	return rem
}

func encode(text []byte) ([][]bool, error) {
	v, capacity := 0, 0
	for i := 1; i < len(blocks); i++ {
		b := blocks[i]
		capacity = b[1]*b[2] + b[3]*(b[2]+1)
		head := 12
		if i >= 10 {
			head = 20
		}
		if len(text)*8+head <= capacity*8 {
			v = i
			break
		}
	}
	if v == 0 {
		return nil, errors.New("qr: the text is too long")
	}
	var bits []bool
	put := func(x, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, x>>i&1 == 1)
		}
	}
	put(4, 4)
	if v >= 10 {
		put(len(text), 16)
	} else {
		put(len(text), 8)
	}
	for _, c := range text {
		put(int(c), 8)
	}
	put(0, min(4, capacity*8-len(bits)))
	put(0, (8-len(bits)%8)%8)
	for p := 0xec; len(bits) < capacity*8; p ^= 0xec ^ 0x11 {
		put(p, 8)
	}
	data := make([]byte, capacity)
	for i, b := range bits {
		if b {
			data[i/8] |= 0x80 >> (i % 8)
		}
	}
	return draw(v, interleave(v, data)), nil
}

func interleave(v int, data []byte) []byte {
	b := blocks[v]
	var parts, checks [][]byte
	for i := range b[1] + b[3] {
		n := b[2]
		if i >= b[1] {
			n++
		}
		parts = append(parts, data[:n])
		checks = append(checks, check(data[:n], b[0]))
		data = data[n:]
	}
	var out []byte
	for i := range b[2] + 1 {
		for _, p := range parts {
			if i < len(p) {
				out = append(out, p[i])
			}
		}
	}
	for i := range b[0] {
		for _, c := range checks {
			out = append(out, c[i])
		}
	}
	return out
}

func draw(v int, code []byte) [][]bool {
	size := 17 + 4*v
	m, fixed := make([][]bool, size), make([][]bool, size)
	for i := range m {
		m[i], fixed[i] = make([]bool, size), make([]bool, size)
	}
	set := func(x, y int, dark bool) {
		if x >= 0 && y >= 0 && x < size && y < size {
			m[y][x], fixed[y][x] = dark, true
		}
	}
	for i := range size {
		set(6, i, i%2 == 0)
		set(i, 6, i%2 == 0)
	}
	ring := func(cx, cy, r int, dark func(d int) bool) {
		for y := -r; y <= r; y++ {
			for x := -r; x <= r; x++ {
				set(cx+x, cy+y, dark(max(x, -x, y, -y)))
			}
		}
	}
	for _, p := range [][2]int{{3, 3}, {size - 4, 3}, {3, size - 4}} {
		ring(p[0], p[1], 4, func(d int) bool { return d != 2 && d != 4 })
	}
	a := align[v]
	for i, x := range a {
		for j, y := range a {
			if i == 0 && j == 0 || i == 0 && j == len(a)-1 || i == len(a)-1 && j == 0 {
				continue
			}
			ring(x, y, 2, func(d int) bool { return d != 1 })
		}
	}
	format := func(mask int) {
		r := mask // level M has the mark 00
		for range 10 {
			r = r<<1 ^ (r>>9)*0x537
		}
		b := (mask<<10 | r) ^ 0x5412
		bit := func(i int) bool { return b>>i&1 == 1 }
		for i := range 6 {
			set(8, i, bit(i))
		}
		set(8, 7, bit(6))
		set(8, 8, bit(7))
		set(7, 8, bit(8))
		for i := 9; i < 15; i++ {
			set(14-i, 8, bit(i))
		}
		for i := range 8 {
			set(size-1-i, 8, bit(i))
		}
		for i := 8; i < 15; i++ {
			set(8, size-15+i, bit(i))
		}
		set(8, size-8, true)
	}
	format(0)
	if v >= 7 {
		r := v
		for range 12 {
			r = r<<1 ^ (r>>11)*0x1f25
		}
		b := v<<12 | r
		for i := range 18 {
			set(size-11+i%3, i/3, b>>i&1 == 1)
			set(i/3, size-11+i%3, b>>i&1 == 1)
		}
	}
	i := 0
	for right := size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for n := range size {
			y := n
			if (right+1)&2 == 0 {
				y = size - 1 - n
			}
			for x := right; x > right-2; x-- {
				if !fixed[y][x] && i < len(code)*8 {
					m[y][x] = code[i/8]>>(7-i%8)&1 == 1
					i++
				}
			}
		}
	}
	best, least := 0, 1<<31
	for mask := range 8 {
		apply(m, fixed, mask)
		format(mask)
		if p := penalty(m); p < least {
			best, least = mask, p
		}
		apply(m, fixed, mask)
	}
	apply(m, fixed, best)
	format(best)
	return m
}

func apply(m, fixed [][]bool, mask int) {
	for y := range m {
		for x := range m {
			var on bool
			switch mask {
			case 0:
				on = (x+y)%2 == 0
			case 1:
				on = y%2 == 0
			case 2:
				on = x%3 == 0
			case 3:
				on = (x+y)%3 == 0
			case 4:
				on = (x/3+y/2)%2 == 0
			case 5:
				on = x*y%2+x*y%3 == 0
			case 6:
				on = (x*y%2+x*y%3)%2 == 0
			case 7:
				on = ((x+y)%2+x*y%3)%2 == 0
			}
			if on && !fixed[y][x] {
				m[y][x] = !m[y][x]
			}
		}
	}
}

func penalty(m [][]bool) (p int) {
	n, dark := len(m), 0
	finder := [11]bool{true, false, true, true, true, false, true}
	for swap := range 2 {
		at := func(a, b int) bool {
			if swap == 1 {
				return m[b][a]
			}
			return m[a][b]
		}
		for a := range n {
			run := 1
			for b := 1; b <= n; b++ {
				if b < n && at(a, b) == at(a, b-1) {
					run++
					continue
				}
				if run >= 5 {
					p += run - 2
				}
				run = 1
			}
			for b := 0; b+11 <= n; b++ {
				one, two := true, true
				for i := range 11 {
					one = one && at(a, b+i) == finder[i]
					two = two && at(a, b+i) == finder[10-i]
				}
				if one || two {
					p += 40
				}
			}
		}
	}
	for y := range n {
		for x := range n {
			if m[y][x] {
				dark++
			}
			if x+1 < n && y+1 < n && m[y][x] == m[y][x+1] && m[y][x] == m[y+1][x] && m[y][x] == m[y+1][x+1] {
				p += 3
			}
		}
	}
	d := dark*20 - n*n*10
	return p + max(d, -d)/(n*n)*10
}
