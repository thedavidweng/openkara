package separator

import (
	"encoding/binary"
	"io"
	"os"
)

const onnxOptimizedByMetadata = "openkara.optimized_by"

func readProtoVarintAt(r io.ReaderAt, cursor *int64, end int64) (uint64, bool) {
	var value uint64
	for shift := uint(0); shift < 64; shift += 7 {
		if *cursor >= end {
			return 0, false
		}
		var b [1]byte
		if _, err := r.ReadAt(b[:], *cursor); err != nil {
			return 0, false
		}
		*cursor++
		if b[0]&0x80 == 0 {
			if shift == 63 && b[0] > 1 {
				return 0, false
			}
			return value | uint64(b[0])<<shift, true
		}
		value |= uint64(b[0]&0x7f) << shift
	}
	return 0, false
}

func skipProtoFieldAt(r io.ReaderAt, cursor *int64, end int64, wireType uint64) bool {
	var length uint64
	switch wireType {
	case 0:
		_, ok := readProtoVarintAt(r, cursor, end)
		return ok
	case 1:
		length = 8
	case 2:
		l, ok := readProtoVarintAt(r, cursor, end)
		if !ok {
			return false
		}
		length = l
	case 5:
		length = 4
	default:
		return false
	}
	if length > uint64(end-*cursor) {
		return false
	}
	*cursor += int64(length)
	return true
}

func skipProtoFieldBytes(b []byte, cursor *int, wireType uint64) bool {
	length := 0
	switch wireType {
	case 0:
		_, n := binary.Uvarint(b[*cursor:])
		if n <= 0 {
			return false
		}
		*cursor += n
		return true
	case 1:
		length = 8
	case 2:
		l, n := binary.Uvarint(b[*cursor:])
		if n <= 0 {
			return false
		}
		*cursor += n
		length = int(l)
	case 5:
		length = 4
	default:
		return false
	}
	if length < 0 || len(b)-*cursor < length {
		return false
	}
	*cursor += length
	return true
}

func readProtoBytes(b []byte, cursor *int) ([]byte, bool) {
	l, n := binary.Uvarint(b[*cursor:])
	if n <= 0 {
		return nil, false
	}
	*cursor += n
	if l > uint64(len(b)-*cursor) {
		return nil, false
	}
	out := b[*cursor : *cursor+int(l)]
	*cursor += int(l)
	return out, true
}

func parseMetadataEntry(b []byte) (key, value string, keyOK, valueOK bool) {
	cursor := 0
	for cursor < len(b) {
		tag, n := binary.Uvarint(b[cursor:])
		if n <= 0 {
			return "", "", false, false
		}
		cursor += n
		field, wireType := tag>>3, tag&7
		if wireType == 2 && (field == 1 || field == 2) {
			entry, ok := readProtoBytes(b, &cursor)
			if !ok {
				return "", "", false, false
			}
			if field == 1 {
				key, keyOK = string(entry), true
			} else {
				value, valueOK = string(entry), true
			}
			continue
		}
		if !skipProtoFieldBytes(b, &cursor, wireType) {
			return "", "", false, false
		}
	}
	return key, value, keyOK, valueOK
}

func onnxOptimizedByONNXRuntime(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false, err
	}
	end := st.Size()
	cursor := int64(0)
	optimized := false
	for cursor < end {
		tag, ok := readProtoVarintAt(f, &cursor, end)
		if !ok {
			return false, nil
		}
		field, wireType := tag>>3, tag&7
		if field == 14 && wireType == 2 {
			length, ok := readProtoVarintAt(f, &cursor, end)
			if !ok || length > uint64(end-cursor) || length > 1<<20 {
				return false, nil
			}
			payload := make([]byte, int(length))
			if _, err := f.ReadAt(payload, cursor); err != nil {
				return false, nil
			}
			cursor += int64(length)
			key, value, keyOK, valueOK := parseMetadataEntry(payload)
			if keyOK && valueOK && key == onnxOptimizedByMetadata {
				optimized = value == "onnxruntime"
			}
			continue
		}
		if !skipProtoFieldAt(f, &cursor, end, wireType) {
			return false, nil
		}
	}
	return optimized, nil
}

func ortGraphOptimizationLevel(optimizedByORT bool) int {
	if optimizedByORT {
		return 0
	}
	return 3
}
