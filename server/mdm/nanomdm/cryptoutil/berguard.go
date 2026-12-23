package cryptoutil

import "errors"

// MaxBERDepth is the maximum allowed nesting depth of a BER-encoded structure
const MaxBERDepth = 64

// maxBERIndefiniteChildren is the maximum number of elements directly inside indefinite-length containers, summed over
// the whole input.
const maxBERIndefiniteChildren = 256

// ErrBERTooDeep is returned by ValidateBERDepth when the input nests more
// constructed BER tags than the caller's cap.
var ErrBERTooDeep = errors.New("BER structure exceeds maximum nesting depth")

// ErrBERTooWide is returned by ValidateBERDepth when the input has more than maxBERIndefiniteChildren elements directly
// inside indefinite-length containers.
var ErrBERTooWide = errors.New("BER structure has too many indefinite-length elements")

// ErrBERExceedsParent is returned by ValidateBERDepth when an element extends past the end of the element that contains
// it.
var ErrBERExceedsParent = errors.New("BER element extends past the element that contains it")

// frame describes an open BER constructed-tag container.
type berFrame struct {
	indefinite bool
	hasChild   bool
	end        int // absolute byte offset where the container's content ends; ignored if indefinite.
	limit      int // offset no element inside the container may extend past: end, or the enclosing limit if indefinite.
}

// ValidateBERDepth walks data as a stream of BER TLV headers without
// allocating any output buffers. It returns ErrBERTooDeep if depth ever exceeds
// maxDepth, ErrBERTooWide if indefinite-length containers hold too many elements, and ErrBERExceedsParent if an element
// extends past the element that contains it.
//
// The walker is otherwise lenient: other malformed BER (truncated lengths,
// indefinite length on a primitive tag, length exceeding remaining bytes)
// returns nil so that pkcs7.Parse can surface the real parse error
// downstream. The only errors this function returns are ErrBERTooDeep, ErrBERTooWide and ErrBERExceedsParent.
func ValidateBERDepth(data []byte, maxDepth int) error {
	if maxDepth < 1 {
		return nil
	}
	stack := make([]berFrame, 0, 16)
	indefiniteChildren := 0

	offset := 0
	for offset < len(data) {
		// Pop any definite-length frames we have walked past.
		for len(stack) > 0 && !stack[len(stack)-1].indefinite && offset >= stack[len(stack)-1].end {
			stack = stack[:len(stack)-1]
		}

		// Inside an indefinite-length frame, two consecutive zero bytes are the end-of-contents marker and close the frame. pkcs7's
		// decoder always reads one child before checking for the marker, so a leading 00 00 is a child there, not a terminator.
		if len(stack) > 0 && stack[len(stack)-1].indefinite && stack[len(stack)-1].hasChild {
			if offset+1 < len(data) && data[offset] == 0x00 && data[offset+1] == 0x00 {
				if offset+2 > stack[len(stack)-1].limit {
					return ErrBERExceedsParent
				}
				offset += 2
				stack = stack[:len(stack)-1]
				continue
			}
		}

		// Parse the tag.
		if offset >= len(data) {
			return nil
		}
		limit := len(data)
		if len(stack) > 0 {
			parent := &stack[len(stack)-1]
			limit = parent.limit
			parent.hasChild = true
			if parent.indefinite {
				indefiniteChildren++
				if indefiniteChildren > maxBERIndefiniteChildren {
					return ErrBERTooWide
				}
			}
		}
		tagByte := data[offset]
		offset++
		constructed := (tagByte & 0x20) != 0
		if (tagByte & 0x1F) == 0x1F {
			// Multi-byte tag: read continuation bytes until one without the high bit.
			for {
				if offset >= len(data) {
					return nil
				}
				b := data[offset]
				offset++
				if b&0x80 == 0 {
					break
				}
			}
		}

		// Parse the length.
		if offset >= len(data) {
			return nil
		}
		lengthByte := data[offset]
		offset++
		var valueLen int
		indefinite := false
		switch {
		case lengthByte == 0x80:
			// Indefinite form: only valid for constructed tags.
			if !constructed {
				return nil
			}
			indefinite = true
		case lengthByte&0x80 == 0:
			// Short form.
			valueLen = int(lengthByte)
		default:
			// Long form: low 7 bits are the count of length bytes (1-8).
			n := int(lengthByte & 0x7F)
			if n == 0 || n > 8 {
				return nil
			}
			if offset+n > len(data) {
				return nil
			}
			var v uint64
			for i := range n {
				v = (v << 8) | uint64(data[offset+i])
			}
			offset += n
			if v > uint64(len(data)) {
				return nil
			}
			valueLen = int(v)
		}

		if constructed {
			if len(stack)+1 > maxDepth {
				return ErrBERTooDeep
			}
			if indefinite {
				stack = append(stack, berFrame{indefinite: true, limit: limit})
			} else {
				end := offset + valueLen
				if end > len(data) {
					return nil
				}
				if end > limit {
					return ErrBERExceedsParent
				}
				stack = append(stack, berFrame{end: end, limit: end})
			}
			continue
		}

		// Primitive tag: skip the value bytes.
		if len(data)-offset < valueLen {
			return nil
		}
		if offset+valueLen > limit {
			return ErrBERExceedsParent
		}
		offset += valueLen
	}
	return nil
}
