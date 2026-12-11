package segment

import "encoding/binary"

func bitsFor(max uint64) int {
	if max == 0 {
		return 1
	}
	n := 0
	for max > 0 {
		n++
		max >>= 1
	}
	return n
}

type bitWriter struct {
	buf   []byte
	acc   uint64
	nbits int
}

func (w *bitWriter) write(v uint64, width int) {
	if width == 0 {
		return
	}
	w.acc |= v << w.nbits
	w.nbits += width
	for w.nbits >= 8 {
		w.buf = append(w.buf, byte(w.acc))
		w.acc >>= 8
		w.nbits -= 8
	}
}

func (w *bitWriter) finish() []byte {
	if w.nbits > 0 {
		w.buf = append(w.buf, byte(w.acc))
		w.acc, w.nbits = 0, 0
	}
	return w.buf
}

type bitReader struct {
	buf   []byte
	acc   uint64
	nbits int
	pos   int
}

func (r *bitReader) read(width int) uint64 {
	if width == 0 {
		return 0
	}
	for r.nbits < width {
		if r.pos < len(r.buf) {
			r.acc |= uint64(r.buf[r.pos]) << r.nbits
			r.pos++
			r.nbits += 8
		} else {
			break
		}
	}
	v := r.acc & ((uint64(1) << width) - 1)
	r.acc >>= width
	r.nbits -= width
	return v
}

func packU64(vals []uint64, width int) []byte {
	w := &bitWriter{}
	for _, v := range vals {
		w.write(v, width)
	}
	return w.finish()
}

func unpackU64(data []byte, n, width int) []uint64 {
	r := &bitReader{buf: data}
	out := make([]uint64, n)
	for i := range out {
		out[i] = r.read(width)
	}
	return out
}

func putUvarint(b []byte, v uint64) []byte {
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(tmp[:], v)
	return append(b, tmp[:n]...)
}

func readUvarint(b []byte, pos *int) uint64 {
	v, n := binary.Uvarint(b[*pos:])
	if n <= 0 {
		*pos = len(b)
		return 0
	}
	*pos += n
	return v
}

func putString(b []byte, s string) []byte {
	b = putUvarint(b, uint64(len(s)))
	return append(b, s...)
}

func readString(b []byte, pos *int) string {
	n := int(readUvarint(b, pos))
	if *pos+n > len(b) {
		*pos = len(b)
		return ""
	}
	s := string(b[*pos : *pos+n])
	*pos += n
	return s
}
